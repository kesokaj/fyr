package show

import "strings"

func incDayMap(m *map[string]int, key string) {
	if *m == nil {
		*m = map[string]int{}
	}
	(*m)[key]++
}

func (s *Summary) verbs(v string, st Stp) {
	a := s.acc(v)
	commit, test := false, false
	firstVerb := st.FirstNonCDVerbIdx()
	for i, verb := range st.Verbs {
		s.recordSearchVerb(a, v, st.TS, verb, i == firstVerb, st.Denied)
		if s.recordGitVerb(strings.Fields(verb)) {
			commit = true
		}
		if strings.Contains(" "+verb+" ", " --no-verify ") {
			s.C.Forbidden["--no-verify"]++
		}
		if strings.HasPrefix(verb, "go test") {
			test = true
		}
	}
	if commit && test {
		s.C.Forbidden["commit chained to test"]++
	}
}

func (s *Summary) recordSearchVerb(a *acc, v string, ts int64, verb string, isFirst, denied bool) {
	switch {
	case IsSQLiteVerb(verb):
		s.recordSQLiteVerb(a, v, ts, verb)
	case isFirst && IsGrepVerb(verb):
		a.grep++
		if denied {
			a.grepBlocked++
		}
		if ts > 0 {
			day := s.day(ts)
			day.GrepCalls[v]++
			if denied {
				incDayMap(&day.GrepBlocked, v)
			}
		}
	}
}

func (s *Summary) recordSQLiteVerb(a *acc, v string, ts int64, verb string) {
	a.sqlite++
	isAST := IsASTVerb(verb)
	isSearch := !isAST && IsSearchVerb(verb)
	if isAST {
		a.ast++
		recordASTSubverbs(a, verb)
	} else if isSearch {
		a.search++
	}
	if ts <= 0 {
		return
	}
	day := s.day(ts)
	day.SQLiteVerbs[v]++
	if isAST {
		incDayMap(&day.ASTVerbs, v)
	} else if isSearch {
		incDayMap(&day.SearchVerbs, v)
	}
}

func recordASTSubverbs(a *acc, verb string) {
	subs := ExtractASTSubverbs(verb)
	if len(subs) == 0 {
		return
	}
	if a.astSubverbs == nil {
		a.astSubverbs = map[string]int{}
	}
	for _, sub := range subs {
		a.astSubverbs[sub]++
	}
}

func (s *Summary) recordGitVerb(w []string) bool {
	if len(w) < 2 || w[0] != "git" {
		return false
	}
	flags := " " + strings.Join(w[2:], " ") + " "
	switch w[1] {
	case "add":
		s.recordForbiddenGitAdd(flags)
	case "push":
		if strings.Contains(flags, " -f ") || strings.Contains(flags, " --force ") {
			s.C.Forbidden["git push --force"]++
		}
	case "commit":
		return true
	}
	return false
}

func (s *Summary) recordForbiddenGitAdd(flags string) {
	if strings.Contains(flags, " -A ") || strings.Contains(flags, " --all ") {
		s.C.Forbidden["git add -A"]++
	}
	if strings.Contains(flags, " . ") {
		s.C.Forbidden["git add ."]++
	}
}
