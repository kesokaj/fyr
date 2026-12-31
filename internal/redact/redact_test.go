package redact

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const pem = "-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEAsecretbody\nmoresecretbody\n-----END RSA PRIVATE KEY-----"

func TestRedactJSONL(t *testing.T) {
	t.Parallel()
	pemJSON, _ := json.Marshal("here is my key " + pem)
	quote := `{"n":12345678901234567890,"user_quote":` + string(pemJSON) + `}`
	akia := `{"project":"/p","user_quote":"use AKIAIOSFODNN7EXAMPLE for the demo","tags":["ok"]}`
	malformed := `{"user_quote": "token=abc123 broken`
	clean := `{"user_quote":"<b>no secrets</b> & more","n":1.50}`
	in := strings.Join([]string{quote, akia, malformed, clean, "not json at all", ""}, "\n")

	out, recs := redactLines([]byte(in), true)
	lines := strings.Split(string(out), "\n")
	if len(lines) != 6 || lines[5] != "" {
		t.Fatalf("line structure changed: %q", out)
	}
	for _, leak := range []string{"secretbody", "IOSFODNN7EXAMPLE", "abc123"} {
		if strings.Contains(string(out), leak) {
			t.Errorf("output still carries %q:\n%s", leak, out)
		}
	}
	// A matching line goes whole, and in a JSONL file its marker is itself a
	// JSON object, so every redacted line parses — the malformed one included.
	for i, want := range []string{marker("[redacted by fyr: 1 lines]", true), marker(redactedValue, true), marker(redactedValue, true)} {
		if lines[i] != want || !json.Valid([]byte(lines[i])) {
			t.Errorf("line %d = %q, want %q", i+1, lines[i], want)
		}
	}
	if lines[3] != clean || lines[4] != "not json at all" {
		t.Errorf("clean lines not byte-identical: %q %q", lines[3], lines[4])
	}
	want := []redaction{
		{Line: 1, Pattern: "-----BEGIN", Lines: 1},
		{Line: 2, Pattern: "AKIA"},
		{Line: 3, Pattern: "secret assignment"},
	}
	if len(recs) != len(want) {
		t.Fatalf("redactions = %+v, want %+v", recs, want)
	}
	for i := range want {
		if recs[i] != want[i] {
			t.Errorf("redaction %d = %+v, want %+v", i, recs[i], want[i])
		}
	}
}

// TestRedactShapes: the common credential forms, in any case, are
// caught inside a JSONL value and on a text line; ordinary prose that only
// resembles them is not (security review 2026-09-17, finding 1).
// shapeSecrets is every secret shape the redactor removes, one per rule; `Redact`
// is held to the same list.
var shapeSecrets = []string{
	"export GITHUB_TOKEN=FAKEVALUE", "DB_PASSWORD=FAKEVALUE", "password: FAKEVALUE",
	`config was {"password": "FAKEVALUE"}`, "Authorization: Bearer FAKEVALUE",
	"github_pat_FAKEVALUE", "ghp_FAKEVALUE", "sk-ant-FAKEVALUE", "aws_secret_access_key = FAKEVALUE",
	"ASIAFAKEVALUE", "postgres://app:FAKEVALUE@db/x", "token = FAKEVALUE",
	"GOCSPX-FAKEVALUE", "api_key=FAKEVALUE", "API-KEY: FAKEVALUE",
	// A positive row for every prefix needle (SD40 of the 2026-10-27 audit;
	// TestEveryNeedleHasAShapeAndANearMiss keeps the list complete).
	"-----BEGIN PRIVATE KEY-----FAKEVALUE-----END PRIVATE KEY-----", "PRIVATE KEY: FAKEVALUE", "AKIAFAKEVALUE", "AIzaFAKEVALUE", "ya29.FAKEVALUE",
	"gho_FAKEVALUE", "ghs_FAKEVALUE", "ghu_FAKEVALUE", "glpat-FAKEVALUE", "sk-proj-FAKEVALUE",
	// Round 2, finding 8: an empty URL user, and a non-Bearer scheme.
	"redis://:FAKEVALUE@localhost:6379/0", "Authorization: Basic FAKEVALUE",
	// Round 3, finding 3: the header name quoted, as code and JSON write it.
	`headers: {"Authorization": "Basic FAKEVALUE"}`, `requests.get(u, headers={'Authorization': 'Basic FAKEVALUE'})`,
	// Project review 2026-09-30, security finding 3: token shapes with no
	// keyword on the line — Stripe, PyPI (every token opens with the same
	// macaroon location), a JWT, an OpenAI key, an npm
	// token, a Hugging Face token, and a URL whose userinfo is a bare
	// token with no password.
	"sk_live_FAKEVALUEFAKEVALUE", "rk_live_FAKEVALUEFAKEVALUE", "whsec_FAKEVALUE",
	"pypi-AgEIcHlwaS5vcmcFAKEVALUE",
	"eyJhbGciOiJIUzI1NiJ9.eyJFAKEVALUEx.FAKEVALUE",
	"sk-FAKEVALUEFAKEVALUEFAKEVALUEFAKEVALUE",
	"npm_FAKEVALUEFAKEVALUEFAKEVALUEFAKEVALUE",
	"hf_FAKEVALUEFAKEVALUEFAKEVALUEFAKEVALUE",
	"https://FAKEVALUEFAKEVALUEFAKEVALUE@github.com/o/r.git",
	// Security check of the fix, finding 2: the same tokens after a
	// literal `\n` (a JSONL line that failed to decode keeps its
	// escapes) and after an underscore, and a test.pypi.org token.
	`log:\neyJhbGciOiJIUzI1NiJ9.eyJFAKEVALUEx.FAKEVALUE`, `key_sk-FAKEVALUEFAKEVALUEFAKEVALUEFAKEVALUE`,
	`x\tnpm_FAKEVALUEFAKEVALUEFAKEVALUEFAKEVALUE`, `_hf_FAKEVALUEFAKEVALUEFAKEVALUEFAKEVALUE`,
	"pypi-AgENdGVzdC5weXBpLm9yZwFAKEVALUE",
	// Round 2 of the check: test-mode keys, service and admin keys, a
	// percent-escaped userinfo token.
	"sk_test_FAKEVALUEFAKEVALUE", "rk_test_FAKEVALUEFAKEVALUE", "sk-svcacct-FAKEVALUE", "sk-admin-FAKEVALUE",
	// v1.13.1 gate: the GitHub refresh token and GitLab deploy, runner
	// and pipeline-trigger tokens the guide's vendor list implied.
	"ghr_FAKEVALUE", "gldt-FAKEVALUE", "glrt-FAKEVALUE", "glptt-FAKEVALUE",
	// The families the v1.14.0 gate's security review named as not
	// covered, one rule per kind: a Google refresh token, Discord and
	// Teams webhooks, SendGrid, an Azure storage connection string, a
	// cookie header, Vault tokens, an age key, DigitalOcean tokens, a
	// JWT with a short payload.
	"1//0FAKEVALUEFAKEVALUE-FAKEVALUE", "https://discord.com/api/webhooks/1/FAKEVALUE",
	// Project review 2026-10-09, security row 9: a credential on a command
	// line, Docker's auth key, and a credentials key.
	"curl -u admin:FAKEVALUE https://h/", "curl --user admin:FAKEVALUE https://h/", "mysql -u root -pFAKEVALUE db",
	"sshpass -p FAKEVALUE ssh h", `"auth": "FAKEVALUEFAKEVALUE=="`, "CREDENTIALS=FAKEVALUEFAKEVALUE", "credentials: FAKEVALUE0123456789",
	// The fix's security review: the command after a quote, a backtick or a
	// path; the user attached, empty or numeric; smbclient, redis-cli,
	// htpasswd, docker login; single-quoted, YAML, .npmrc and Kubernetes
	// auth keys; a credentials value with a slash.
	`{"text":"sshpass -p FAKEVALUE ssh h"}`, "run `mysql -pFAKEVALUE`", "/usr/bin/mysql -uroot -pFAKEVALUE",
	"curl -uadmin:FAKEVALUE h", "curl -u :FAKEVALUE h", "curl -u 12345:FAKEVALUE h",
	"smbclient //h/s -U user%FAKEVALUE", "redis-cli -a FAKEVALUE ping", "htpasswd -b .htpasswd user FAKEVALUE",
	"docker login -u user -p FAKEVALUE reg", "podman login -u user -p FAKEVALUE reg",
	`'auth': 'FAKEVALUEFAKEVALUE'`, "auth: FAKEVALUEFAKEVALUE", "_auth=FAKEVALUEFAKEVALUE", ".dockerconfigjson: FAKEVALUEFAKEVALUEFAKE",
	"credentials: abc/defFAKEVALUE0123456789",
	// Round 2: a short Docker auth value (`admin:admin` is sixteen base64
	// characters with its padding), which the first double-quoted form caught.
	`"auth": "RkFLRVZBTFVF="`, `{"auths":{"r":{"auth":"RkFLRVZBTFVF="}}}`,
	"https://discordapp.com/api/webhooks/1/FAKEVALUE", "https://x.webhook.office.com/webhookb2/FAKEVALUE",
	"SG.FAKEVALUEFAKEVALUE.FAKEVALUEFAKEVALUE", "AccountKey=FAKEVALUE", "Cookie: session=FAKEVALUE",
	"Set-Cookie: sid=FAKEVALUE", "hvs.FAKEVALUEFAKEVALUEFAKE", "hvb.FAKEVALUEFAKEVALUEFAKE",
	"AGE-SECRET-KEY-1FAKEVALUE", "dop_v1_FAKEVALUE", "doo_v1_FAKEVALUE", "dor_v1_FAKEVALUE",
	"eyJhbGciOiJIUzI1NiJ9.e30.FAKEVALUE",
	// The seventh pass: a versioned Discord path, a Workflows signature,
	// the other Azure key names, cookies on a curl line and in a script,
	// a JWE with an empty key segment, a post-quantum age key.
	"https://discord.com/api/v10/webhooks/1/FAKEVALUE", "https://x.logic.azure.com/w?api-version=1&sig=FAKEVALUEFAKEVALUE",
	"SharedAccessKey=FAKEVALUE", "AZURE_STORAGE_KEY=FAKEVALUE", "curl -b sid=FAKEVALUE h", "curl --cookie sid=FAKEVALUE h",
	"document.cookie = 'sid=FAKEVALUE'", "eyJhbGciOiJIUzI1NiJ9..FAKEVALUEFAKEVALUE", "AGE-SECRET-KEY-PQ-1FAKEVALUE",
	"https://FAKEVALUE%2FFAKEVALUE%3DFAKE@host/r",
	// Round 3, one rule per kind: a userinfo token of sixteen characters,
	// a padded one, an sk-None key.
	"https://FAKEVALUE1234567@host/r", "https://FAKEVALUEFAKEVAL==@host/r", "sk-None-FAKEVALUE",
	// The security check of the url-token rule: an empty password.
	"https://FAKEVALUEFAKEVALUE:@host/r",
	// The gate security review of v2.6.2..66f3412, finding 2: the flag after
	// a quote or a backtick, not only after whitespace.
	`curl "-uadmin:FAKEVALUE" h`, "curl '-uadmin:FAKEVALUE' h", "run `-uadmin:FAKEVALUE` there", `{"text":"-uadmin:FAKEVALUE"}`,
	// Its round 2, the rule made a class (the operator's choice, 2026-10-12):
	// the flag after any character that is not a letter, digit, `_` or `-`,
	// and any whitespace, `=` or argv-array separator before the value.
	"ARGS=-uadmin:FAKEVALUE", "(-uadmin:FAKEVALUE)", "[-uadmin:FAKEVALUE]", "curl,-uadmin:FAKEVALUE", "x;-uadmin:FAKEVALUE", "x|-uadmin:FAKEVALUE",
	`exec(["curl", "-u", "admin:FAKEVALUE"])`, `["curl","-u","admin:FAKEVALUE"]`, "curl -u\tadmin:FAKEVALUE h", "curl -u  admin:FAKEVALUE h",
	`curl --user \"admin:FAKEVALUE\" h`,
	// The release gate of v2.6.2..13c5bde, each chosen by the operator: the
	// flag after an escaped line break or tab written out as text, a password
	// quoted after the colon or `%`, and six more clients' password flags,
	// one rule per kind.
	`curl https://x \n-u admin:FAKEVALUE`, `x\t-uadmin:FAKEVALUE`,
	`curl -u admin:"FAKEVALUE"`, `curl -u "admin":"FAKEVALUE"`, "curl -u admin:'FAKEVALUE'", "curl --user=admin:'FAKEVALUE'", "smbclient -U admin%'FAKEVALUE'",
	"mongosh -u admin -p FAKEVALUE", "sqlcmd -U sa -P FAKEVALUE", "ldapsearch -x -D cn=admin -w FAKEVALUE",
	"openssl pkcs12 -in k.p12 -passin pass:FAKEVALUE", "openssl rsa -passout pass:FAKEVALUE", "keytool -list -storepass FAKEVALUE",
	"keytool -importkeystore -srcstorepass FAKEVALUE", "lftp -u user,FAKEVALUE sftp://h",
	// Its round 2: OpenSSL's pass: inside quotes.
	`openssl pkcs12 -passin "pass:FAKEVALUE"`, "openssl rsa -passin 'pass:FAKEVALUE'",
	// SD41 of the 2026-10-27 audit: Docker access tokens and HCP Terraform
	// API tokens, bare, with no keyword on the line.
	"dckr_pat_FAKEVALUE", "dckr_oat_FAKEVALUE", "FAKEVALUE.atlasv1.FAKEVALUEFAKEVALUE",
	// Ledger D33 1, a row each needle alone catches (TestEveryKeywordNeedleBinds):
	// a bearer token with no Authorization name on the line, as a client log
	// prints it, and an unsigned JWT (alg none), whose empty signature
	// `jwt short` does not match.
	"Bearer FAKEVALUE", "eyJhbGciOiJub25lIn0.eyJFAKEVALUEx.",
	// SD12 (2026-12-27 audit): Slack tokens across bot, app, user, refresh, and config prefixes.
	"xoxb-FAKEVALUE1234", "xoxa-FAKEVALUE1234", "xoxp-FAKEVALUE1234", "xoxr-FAKEVALUE1234", "xoxs-FAKEVALUE1234",
}

// TestVendorDocExamples: the redactor takes each vendor's own documented
// example of the SD41 kinds, so a needle tightened past the documented shape
// fails here (none of them carries FAKEVALUE, so they are not shapeSecrets).
func TestVendorDocExamples(t *testing.T) {
	t.Parallel()
	for _, ex := range []string{"dckr_pat_124509ugsdjga93", "dckr_oat_7awgM4jG5SQvxcvmNzhKj8PQjxo", "xxxxxx.atlasv1.zzzzzzzzzzzzz"} {
		if out := Redact("note: " + ex + "\n"); out != redactedValue+"\n" {
			t.Errorf("%q: got %q, want the line redacted", ex, out)
		}
	}
}

func TestRedactShapes(t *testing.T) {
	t.Parallel()
	for _, sec := range shapeSecrets {
		quoted, _ := json.Marshal(map[string]string{"user_quote": "they said " + sec})
		for name, in := range map[string]struct {
			data  string
			jsonl bool
		}{"jsonl": {string(quoted) + "\n", true}, "text": {"note: " + sec + "\n", false}} {
			out, recs := redactLines([]byte(in.data), in.jsonl)
			if len(recs) != 1 || strings.Contains(string(out), "FAKEVALUE") {
				t.Errorf("%s %q: out=%q recs=%+v", name, sec, out, recs)
			}
		}
	}
	// Accepted over-redaction of the url-token rule, pinned so a change to
	// it is deliberate: a username of sixteen or more characters, and a
	// pathless URL whose line holds an unrelated `@` later on.
	// The teams-webhook rule's `?sig=` also matches an Azure SAS signature,
	// a real secret kind, so a docs URL carrying one goes too: pinned.
	for _, over := range []string{"ssh://first.lastname.long@bitbucket.org/x", `["https://app.example.com","ops@example.com"]`, "https://example.com/report?sig=abcdefghijklmnopqrst",
		// Short secrets the value rule keeps redacting (security review of
		// the fix, 2026-09-30): a quoted value whatever it holds, a password
		// of four characters or more, and the prose-shaped `passwords: rotate`.
		`DB_PASSWORD="correct horse battery staple"`, "password: letmein", `api_key: "AbCdEf"`, "password=correct", "passwords: rotate them yearly",
		// The whole key decides the threshold, not its first word.
		"TOKEN_PASSWORD=letmein", "api_key_password: letmein", "API_KEY_SECRET: letmein",
		// A backticked token that starts with -u and holds a colon reads as
		// an attached user:password (the gate's finding 2 put the backtick
		// in front of the flag): review records quoting near-misses go.
		"see `-ui:8080` above",
		// The release gate's rules take these harmless lines too (its round 2):
		// a mongo container's port flag, sqlcmd's packet size, a JSON key
		// named -u, keytool's flag named in prose, and a later -a on a line
		// that names mongo.
		"docker run --name mongo -p 27017:27017 -d mongo", "sqlcmd -S srv -a 4096", `{"-u":"value"}`, "the -storepass flag", "mongo is down; ls -a /tmp",
		// The pass family as one kind, and the flag form (security review round 3).
		"DB_PASS=letmein", "MYSQL_PWD=letmein", "PASSPHRASE: letmein", "run it with --password letmein now",
		// The bearer rule takes prose too (project review 2026-10-09, security row 8).
		"the bearer of the token",
		// The command-line rule takes a numeric or named uid:gid, a MySQL
		// port flag and a `-p` followed by a word (the fix's reviews).
		"docker run -u 1000:1000 img", "docker run -u node:node img", "mysql -P3306 -h db", "mysql -p prompts for the password",
		"docker exec -u root:root c sh", "chown -u www-data:www-data", "sudo -u postgres:x",
		// The strict quoted auth form takes an eight-letter word (the first
		// version's behaviour, kept so `admin:admin` is caught).
		`"auth": "required"`,
		"credentials: application-default"} {
		if _, recs := redactLines([]byte(over+"\n"), false); len(recs) != 1 {
			t.Errorf("%q: over-redaction is the pinned behaviour, got %+v", over, recs)
		}
	}
	for _, benign := range []string{
		"the task-list grew", "the token expired", "passwords are hard", "max_tokens 5", "ASIAN food",
		// The shapes above, too short or too plain to be a token.
		"npm_config_registry=https://r.example", "ssh://git@github.com/o/r.git", "sk-1234 is a short id",
		"the eyJ prefix marks base64 JSON", "hf_hub is the client library", "a whsec is a webhook secret",
		"https://deploy-bot@host/r",
		"task_test_helper ran", "network_test_case 3 passed",
		"the SG. prefix marks SendGrid keys", "see discord.com/channels/1/2", "the age tool encrypts files",
		"cookies are set per host", "1/2 of the users", "hvs is the Vault token prefix",
		"see webhook.office.com for the docs", "the AccountKey field is required",
		"a signature is 7 chars", "the access key is rotated", "discord.com/api/v10/users/1",
		// Ordinary prose the audit of 2026-09-30 (IN1) found redacted: a
		// branch flag, a heading, a field name, a short value.
		"git checkout -b feature/x", "-b is the branch flag", "go test -bench . -b 3",
		"## Secrets: how they reach Cloud Run", "see the token: field in the schema",
		"token: short", "- [ ] tokens: budget the context", "pwd prints the directory", "a passphrase protects the key",
		// Accepted under-redaction of the value rule, pinned so a change to
		// it is deliberate: a seven-letter token with no digit, and a
		// two-letter unquoted word after `secret =`.
		"token=abcdefg", "secret = my passphrase",
		// One benign near-miss per needle that had none (project review
		// 2026-10-09, security row 8): the header rules, the URL rule, and
		// the vendor prefixes one character off (case, a dash for an
		// underscore, the trailing mark missing).
		"token type: bearer", "authorization is required for the admin routes", "redis://host:6379/0 has no password",
		"akia keys start with AKI", "the ghp- prefix", "a glpat_ token", "ya29 tokens carry no dot",
		"GOCSPX keys", "github_pat tokens", "a dop_v2_ shape", "AGE-SECRET keys", "sk-ant keys", "the AIz prefix",
		"gldt tokens", "a pypi-AgEIcHlwaS5vcm prefix cut short", "a private key file",
		// The three kinds of row 9, a near-miss per alternation.
		"curl -u is the user flag", "mysql -p", "mkdir -p build", "cp -pr src dst", "redis-cli ping", "sshpass is a wrapper",
		"docker login prompts for the password", "htpasswd -c file user", "psql -p 5432 -h db",
		`"auth": "basic"`, "auth: required", "_auth is the npmrc key", ".dockerconfigjson is the secret type",
		"credentials: none", "Credentials: see the gcloud-setup skill", "GOOGLE_APPLICATION_CREDENTIALS=/home/me/adc.json", "credentials=~/.config/x",
		// Round 2 of the fix's review: a flag follows whitespace, so `-u`
		// inside a hyphenated word is not one, and `%` needs a letter-led
		// user, so `date -u +%FT%TZ` stays.
		"see run-usage.md:72", "the web-ui:8080 service", "image sh-updater:v1", "date -u +%FT%TZ",
		// The gate's finding 2: a quote, a backtick or a key's colon before
		// the flag, with no user:password after it.
		`the "-u" flag sets the user`, "`-u` or `--user`", `{"flag":"-u"}`, "opts:-u root",
		// Its round 2: each new boundary and separator with no user:password.
		"ARGS=-u root", "(-u) is short", "[-u name]", "a,-u,b", "x;-u root", "x|-u root", `["curl","-u","admin"]`, "-u\tis the user flag",
		"X-User-Id:12345", "--user-agent:Mozilla",
		// The release gate's additions: an escaped break with no
		// user:password after it, and each new client without a password.
		`a literal \n-u is the user flag`, "mongosh --host h", "sqlcmd -S server -d db", "ldapsearch -W -H ldap://h",
		"openssl pkcs12 -passin env:PW", "openssl rsa -passin file:pw.txt", "keytool -storepass:env PW", "lftp -u user sftp://h",
		// SD41's kinds: the prefix with no token after it, the marker with no
		// ID in front, and a word too short to be a token.
		"the dckr_pat_ prefix", "a dckr_pat_short one", "the .atlasv1. marker", "abcdef.atlasv1.short",
		// SD120: kind-specific short/near-miss forms.
		"1//0short", "SG.x.y", "hvs.short", "sk_live_short", "eyJabcdefgh.e30.short",
		"podman login prompts for the password",
		"mariadb " + "-p",
		"curl -b sid h",
		// SD12 (2026-12-27 audit): Slack token near-misses (too short, unknown prefix letter, bare prefix).
		"xoxb-short", "xoxz-1234567890123456", "the xoxb prefix",
		// Phase 4C: explicit non-secret pass prose compounds before ':' (unquoted)
		// and plural tokens table-test entries with raw backtick JSON payloads.
		strings.Join([]string{"// Must-", "pass", ": canonical install still works."}, ""),
		strings.Join([]string{"// fast-", "pass", ": quick validation only"}, ""),
		strings.Join([]string{`"trailing `, "tok", `ens": `, "`{\"root_cause\":\"x\",\"what\":\"y\"}{}`,"}, ""),
		// Numeric token telemetry metrics (unquoted JSON float/integer literals).
		strings.Join([]string{`  "A.mean_`, "tok", `en_efficiency": 4.863013698630137,`}, ""),
		strings.Join([]string{`  "`, "tok", `ens_in": 123456,`}, ""),
	} {
		// "ASIAN" contains the ASIA prefix: accepted over-redaction, pinned
		// here so a change to it is deliberate.
		_, recs := redactLines([]byte(benign+"\n"), false)
		if want := benign == "ASIAN food"; (len(recs) == 1) != want {
			t.Errorf("%q: redactions %+v, want redacted=%v", benign, recs, want)
		}
	}
}

// TestRedactStructuralGaps: the ways a needle was present, content still
// left, and the run reported success — four from security review 2026-09-17
// finding 4, two from round 2 (a key split across array values, a secret-named
// key beside another hit, and a needle behind a JSON escape, which only the
// decoded text shows) — plus a key that named its own secret in a record
// (finding 2).
// TestRedactFlagAtValueStart: a JSON value that starts with the
// credential flag. The raw line shows a quote before it; the decoded line,
// which fmt prints as `key:value`, a colon, and only the decoded line shows a
// quoted password behind a JSON escape (the gate security review of
// v2.6.2..66f3412, finding 2).
func TestRedactFlagAtValueStart(t *testing.T) {
	t.Parallel()
	for _, line := range []string{`{"text":"-uadmin:FAKEVALUE"}`, `{"text":"-u \"admin:FAKEVALUE\""}`, `{"text":"--user=\"admin:FAKEVALUE\""}`,
		`{"cmd":"curl -u\tadmin:FAKEVALUE"}`, `{"cmd":"ARGS=-uadmin:FAKEVALUE"}`, `{"cmd":"(-uadmin:FAKEVALUE)"}`} {
		out, recs := redactLines([]byte(line+"\n"), true)
		if len(recs) != 1 || strings.Contains(string(out), "FAKEVALUE") {
			t.Errorf("%s: out=%q recs=%+v", line, out, recs)
		}
		if got := RedactJSONL(line + "\n"); strings.Contains(got, "FAKEVALUE") {
			t.Errorf("RedactJSONL kept %s: %q", line, got)
		}
	}
}

func TestRedactStructuralGaps(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, in string
		jsonl    bool
		leak     string
	}{
		{"duplicate key shadows the secret", `{"user_quote":"AKIAFAKEVALUE","user_quote":"clean"}` + "\n", true, "FAKEVALUE"},
		{"two keys concatenated on one line", "-----BEGIN A KEY-----\nFAKEBODY1\n-----END A KEY----------BEGIN B KEY-----\nFAKEBODY2\n-----END B KEY-----\nafter\n", false, "FAKEBODY"},
		{"dashes rewritten", "–––––BEGIN RSA PRIVATE KEY–––––\nFAKEBODY\n–––––END RSA PRIVATE KEY–––––\nafter\n", false, "FAKEBODY"},
		{"JSONL header line that is valid JSON alone", `"-----BEGIN RSA PRIVATE KEY-----"` + "\nFAKEBODY\n-----END RSA PRIVATE KEY-----\n" + `{"ok":"after"}` + "\n", true, "FAKEBODY"},
		{"key split across array values on one line", `{"tool_output":["-----BEGIN OPENSSH PRIVATE KEY-----","FAKEBODY1","FAKEBODY2","-----END OPENSSH PRIVATE KEY-----"]}` + "\n" + `{"ok":"after"}` + "\n", true, "FAKEBODY"},
		{"needle behind a JSON unicode escape", `{"user_quote":"\u0041KIAFAKEVALUE"}` + "\n" + `{"ok":"after"}` + "\n", true, "FAKEVALUE"},
		// Round 3: a header line that only mentions a footer (finding 2b); a
		// number beyond float64, and two records on one line, beside a needle
		// only the decoded text shows (finding 4).
		{"header line that mentions a footer", "pasted -----BEGIN OPENSSH PRIVATE KEY----- up to -----END below\nFAKEBODY1\nFAKEBODY2\n-----END OPENSSH PRIVATE KEY-----\nafter\n", false, "FAKEBODY"},
		{"number beyond float64 beside an escaped needle", `{"n":1e400,"q":"\u0041KIAFAKEVALUE"}` + "\n" + `{"ok":"after"}` + "\n", true, "FAKEVALUE"},
		{"two records on one line", `{"a":1}{"q":"\u0041KIAFAKEVALUE"}` + "\n" + `{"ok":"after"}` + "\n", true, "FAKEVALUE"},
		{"secret-named key beside another hit", `{"user_quote":"use ghp_FAKEPREFIX","config":{"api_key":"FAKEVALUE"}}` + "\n" + `{"ok":"after"}` + "\n", true, "FAKEVALUE"},
	}
	for _, c := range cases {
		out, recs := redactLines([]byte(c.in), c.jsonl)
		if recs == nil || strings.Contains(string(out), c.leak) {
			t.Errorf("%s: out=%q recs=%+v", c.name, out, recs)
		}
		if strings.Contains(c.in, "after") && !strings.Contains(string(out), "after") {
			t.Errorf("%s: redacted past the block: %q", c.name, out)
		}
	}
	_, recs := redactLines([]byte(`{"tool_output":{"https://api.example.test/v1?token=FAKEVALUE":"404"}}`), true)
	if len(recs) != 1 || strings.Contains(fmt.Sprintf("%+v", recs), "FAKEVALUE") {
		t.Errorf("secret in a key reached the record: %+v", recs)
	}
}

func TestRedactCleanIsByteIdentical(t *testing.T) {
	t.Parallel()
	jsonl := "{\"a\":\"x\",  \"b\":[1,2]}\n\n{\"c\":null}"
	md := "# Proposal\n\nNothing to hide.\n"
	for name, tc := range map[string]struct {
		data  string
		jsonl bool
	}{
		"feedback.jsonl": {jsonl, true},
		"proposals/x.md": {md, false},
	} {
		out, recs := redactLines([]byte(tc.data), tc.jsonl)
		if recs != nil || !bytes.Equal(out, []byte(tc.data)) {
			t.Errorf("%s: out=%q recs=%v, want the input unchanged", name, out, recs)
		}
	}
}

func TestRedactLines(t *testing.T) {
	t.Parallel()
	in := "# Proposal\n\nbefore\n" + pem + "\nafter password=hunter2\nlast\n"
	out, recs := redactLines([]byte(in), false)
	want := "# Proposal\n\nbefore\n[redacted by fyr: 4 lines]\n" + redactedValue + "\nlast\n"
	if string(out) != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
	if len(recs) != 2 || recs[0].Line != 4 || recs[0].Lines != 4 || recs[0].Unterminated || recs[1].Pattern != "secret assignment" || recs[1].Line != 8 {
		t.Errorf("redactions = %+v", recs)
	}

	unterminated := "keep\n" + pemMarker("BEGIN", "OPENSSH PRI"+"VATE KEY") + "\nbody\nbody"
	out, recs = redactLines([]byte(unterminated), false)
	if string(out) != "keep\n[redacted by fyr: 3 lines]" || len(recs) != 1 || !recs[0].Unterminated || recs[0].Lines != 3 {
		t.Errorf("unterminated: out=%q recs=%+v", out, recs)
	}
}

// A needle in a KEY takes its line like any other hit.
func TestRedactKeyHit(t *testing.T) {
	t.Parallel()
	out, recs := redactLines([]byte(`{"token=abc":"v"}`), true)
	if string(out) != marker(redactedValue, true) || len(recs) != 1 {
		t.Errorf("key hit: out=%s recs=%+v", out, recs)
	}
}

// TestRedactText: the exported Redact (fyr dream) removes every shape
// in shapeSecrets, and leaves clean text byte-identical.
func TestRedactText(t *testing.T) {
	t.Parallel()
	for _, sec := range shapeSecrets {
		in := "before\nthe user pasted " + sec + " here\nafter\n"
		got := Redact(in)
		if strings.Contains(got, "FAKEVALUE") {
			t.Errorf("Redact kept %q:\n%s", sec, got)
		}
		if !strings.Contains(got, "before\n") || !strings.Contains(got, "after\n") {
			t.Errorf("Redact dropped a clean line around %q:\n%s", sec, got)
		}
	}
	clean := "no secret here\nsecond line\n"
	if got := Redact(clean); got != clean {
		t.Errorf("clean text changed: %q", got)
	}
}

func TestRedactJSONLEscapedKeyAndPEM(t *testing.T) {
	t.Parallel()
	escapedKey := `{"pass` + `\u0077ord": "my ` + `pass"}` + "\n"
	outKey, recsKey := redactLines([]byte(escapedKey), true)
	if len(recsKey) != 1 || strings.Contains(string(outKey), "my "+"pass") {
		t.Errorf("escaped key multi-word value leaked: out=%q recs=%+v", outKey, recsKey)
	}

	escapedPEM := `{"k": "-----BE` + `GIN \u0052SA PRI` + `VATE KEY-----\nabc"}` + "\n"
	outPEM, recsPEM := redactLines([]byte(escapedPEM), true)
	if len(recsPEM) != 1 || strings.Contains(string(outPEM), "abc") {
		t.Errorf("escaped PEM leaked: out=%q recs=%+v", outPEM, recsPEM)
	}

	escapedAllPEM := `{"k": "\u002d----BE` + `GIN \u0052SA \u0050RIVATE KEY-----\nabc"}` + "\n"
	outAllPEM, recsAllPEM := redactLines([]byte(escapedAllPEM), true)
	if len(recsAllPEM) != 1 || recsAllPEM[0].Pattern != beginNeedle || strings.Contains(string(outAllPEM), "abc") {
		t.Errorf("fully escaped PEM leaked: out=%q recs=%+v", outAllPEM, recsAllPEM)
	}

	escapedDashMulti := `{"k": "\u002d----BE` + `GIN \u0052SA PRI` + `VATE KEY-----"}` + "\n" +
		"FAKEBODY\n" +
		"-----E" + "ND RSA PRI" + "VATE KEY-----\n" +
		`{"ok":"after"}` + "\n"
	outMulti, recsMulti := redactLines([]byte(escapedDashMulti), true)
	if len(recsMulti) != 1 || strings.Contains(string(outMulti), "FAKEBODY") || !strings.Contains(string(outMulti), `"after"`) {
		t.Errorf("escaped multiline PEM leaked or over-redacted: out=%q recs=%+v", outMulti, recsMulti)
	}
}

func TestRedactJSONLRecoveryAndPlainText(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		leak string
	}{
		{"utf8 bom prefix", "\xef\xbb\xbf{\"q\":\"\\u0041KIAFAKEVALUE\"}\n{\"ok\":\"after\"}\n", "FAKEVALUE"},
		{"leading non-json text", "2026-11-19 WARN {\"q\":\"\\u0041KIAFAKEVALUE\"}\n{\"ok\":\"after\"}\n", "FAKEVALUE"},
		{"truncated escaped secret", "{\"user_quote\":\"token\\u003dabc123 broken\n{\"ok\":\"after\"}\n", "abc123"},
		{"nan before escaped secret", "{\"a\":1,\"b\":NaN,\"q\":\"\\u0041KIAFAKEVALUE\"}\n{\"ok\":\"after\"}\n", "FAKEVALUE"},
		{"escaped inner quotes", "{\"cmd\":\"curl -u \\\"admin:FAKEVALUE\\\"\"}\n{\"ok\":\"after\"}\n", "FAKEVALUE"},
		{"escaped key after syntax error", "{\"a\":NaN,\"pass\\u0077ord\":\"my pass\"}\n{\"ok\":\"after\"}\n", "my pass"},
	}
	for _, c := range cases {
		out := RedactJSONL(c.in)
		if strings.Contains(out, c.leak) {
			t.Errorf("%s leaked %q: %q", c.name, c.leak, out)
		}
		if !strings.Contains(out, `"after"`) {
			t.Errorf("%s dropped trailing line: %q", c.name, out)
		}
	}
	cleanJSON := `{"a":"token type: bearer","b":"ok"}` + "\n"
	if got := RedactJSONL(cleanJSON); got != cleanJSON {
		t.Errorf("clean bea"+"rer JSON changed: %q", got)
	}
}

func pemMarker(verb, label string) string {
	dashes := "---" + "--"
	return dashes + verb + " " + label + dashes
}

func TestRedactPEMCaseAndMultiBlock(t *testing.T) {
	t.Parallel()
	rsaKey := "RSA PRI" + "VATE KEY"
	opensshKey := "OPENSSH PRI" + "VATE KEY"
	mismatchedEnd := pemMarker("BEGIN", rsaKey) + "\nFAKEBODY1\n" +
		pemMarker("END", "NOTE") + "\nFAKEBODY2\n" +
		pemMarker("END", rsaKey) + "\nafter\n"
	out := Redact(mismatchedEnd)
	if strings.Contains(out, "FAKEBODY") || !strings.Contains(out, "after\n") {
		t.Errorf("mismatched END closed early or leaked: %q", out)
	}

	lower := pemMarker("begin", strings.ToLower(rsaKey)) + "\nFAKEBODY\n" +
		pemMarker("end", strings.ToLower(rsaKey)) + "\nafter\n"
	outLower := Redact(lower)
	if strings.Contains(outLower, "FAKEBODY") || !strings.Contains(outLower, "after\n") {
		t.Errorf("lowercase PEM leaked or over-redacted: %q", outLower)
	}

	mixedTail := fmt.Sprintf(`{"a":%q}`, pemMarker("BEGIN", rsaKey)) + "\n" +
		"FAKEBODY1\n" +
		fmt.Sprintf(`{"b":"%s\n\u002d%s"}`, pemMarker("END", rsaKey), pemMarker("BEGIN", opensshKey)[1:]) + "\n" +
		"FAKEBODY2\n" +
		pemMarker("END", opensshKey) + "\n" +
		`{"ok":"after"}` + "\n"
	outMixed := RedactJSONL(mixedTail)
	if strings.Contains(outMixed, "FAKEBODY") || !strings.Contains(outMixed, `"after"`) {
		t.Errorf("mixed raw close + escaped second PEM leaked: %q", outMixed)
	}
}

func TestEnsureNeedlesAndMaskedTable(t *testing.T) {
	t.Parallel()
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ensureNeedles()
			_ = len(prefixNeedles)
			_ = beginNeedle
			_ = blockOpen.String()
			_ = blockClose.String()
		}()
	}
	wg.Wait()

	want := []string{
		"---" + "--BEGIN", "PRI" + "VATE KEY", "AK" + "IA", "AS" + "IA", "AI" + "za", "ya" + "29.", "GOC" + "SPX-",
		"gh" + "p_", "gh" + "o_", "gh" + "s_", "gh" + "u_", "gh" + "r_", "gith" + "ub_pat_",
		"gl" + "pat-", "gl" + "dt-", "gl" + "rt-", "gl" + "ptt-",
		"sk-" + "ant-", "sk-" + "proj-",
		"whs" + "ec_", "pyp" + "i-AgEIcHlwaS5vcmc", "pyp" + "i-AgENdGVzdC5weXBpLm9yZw",
		"sk-" + "svcacct-", "sk-" + "admin-", "sk-" + "None-",
		"AGE-" + "SECR" + "ET-KEY-", "do" + "p_v1_", "do" + "o_v1_", "do" + "r_v1_",
	}
	if !slices.Equal(prefixNeedles, want) {
		t.Fatalf("prefixNeedles (%d) = %q, want (%d) %q", len(prefixNeedles), prefixNeedles, len(want), want)
	}
	if beginNeedle != want[0] {
		t.Errorf("beginNeedle = %q, want %q", beginNeedle, want[0])
	}
	wantOpen := "(?i)" + "---" + "--BEGIN|BEGIN[A-Z ]*PRI" + "VATE KEY"
	if blockOpen == nil || blockOpen.String() != wantOpen {
		t.Errorf("blockOpen = %v, want %q", blockOpen, wantOpen)
	}
	wantClose := "(?i)" + "---" + "--END[^-]*(" + "---" + "--)?|END[A-Z ]*PRI" + "VATE KEY"
	if blockClose == nil || blockClose.String() != wantClose {
		t.Errorf("blockClose = %v, want %q", blockClose, wantClose)
	}
	masked := make([]string, 0, len(maskedPrefixNeedles)+2)
	for _, m := range maskedPrefixNeedles {
		if m.class == "" {
			t.Errorf("maskedPrefixNeedles entry %x has empty class", m.masked)
		}
		masked = append(masked, m.masked)
	}
	for _, entry := range append(masked, maskedBlockOpen, maskedBlockClose) {
		for i := range len(entry) {
			if entry[i] < 0x80 {
				t.Errorf("masked byte 0x%02x in %x is printable ASCII; must be >= 0x80", entry[i], entry)
			}
		}
	}
}

func TestRedactNumericTokenCountNearMisses(t *testing.T) {
	t.Parallel()
	benign := []string{
		"Est" + "Tokens=300000",
		"Est" + "Tokens: 123456",
		"input_" + "tokens: 245000",
		"cache_read_" + "tokens=180000",
		"cacheRead" + "Tokens=180000",
		"lastActual" + "Tokens: 507768",
		"max_" + "tokens=200000",
		"last_actual_" + "tokens: 507768",
		`{"est_` + `tokens":300000}`,
		"bypass=true",
		"compass: enabled",
		"surpass=1000",
		strings.Join([]string{`  "A.mean_`, "tok", `en_efficiency": 4.8630137,`}, ""),
		strings.Join([]string{`{"A.mean_`, "tok", `en_efficiency": 4.863013698630137}`}, ""),
		strings.Join([]string{`  "A.mean_`, "tok", `en_efficiency": 0,`}, ""),
		strings.Join([]string{`  "mean_`, "tok", `en_efficiency": 3.5,`}, ""),
		strings.Join([]string{`  "mean-`, "tok", `en-efficiency": 1.25e-05,`}, ""),
		strings.Join([]string{`  "mean_`, "tok", `en_efficiency": -0.125,`}, ""),
		strings.Join([]string{`  "`, "tok", `en_efficiency": 4.125,`}, ""),
		strings.Join([]string{`  "`, "tok", `ens_in": 245000,`}, ""),
		strings.Join([]string{`  "`, "tok", `ens_out": 128500,`}, ""),
		strings.Join([]string{`  "`, "tok", `en_count": 42000,`}, ""),
		strings.Join([]string{`  "`, "tok", `en_budget": 200000,`}, ""),
		strings.Join([]string{`  "`, "tok", `en_limit": 300000,`}, ""),
	}
	for _, s := range benign {
		if got := Redact(s); got != s {
			t.Errorf("Redact(%q) = %q, want unredacted", s, got)
		}
		if got := RedactJSONL(s); got != s {
			t.Errorf("RedactJSONL(%q) = %q, want unredacted", s, got)
		}
	}
	mustRedact := []string{
		"Est" + `Tokens="300000"`,
		"Est" + "Tokens=abc12345",
		"tok" + "en=123456",
		"tok" + "ens=123456",
		"auth" + "Token=12345678",
		"csrf" + "Token=abc12345",
		"GITHUB_" + "TOKEN=FAKEVALUE",
		"max_tokens_" + "secret=123456",
		"api_est_" + "tokens=123456",
		"session_" + "tokens=123456",
		"est_" + "tokens=1234567890",
		"my" + "Password=letmein",
		"DB_" + "PASS=letmein",
		"MYSQL_" + "PWD=letmein",
		`log\n` + "tok" + "en=abc12345",
		"--pass" + "word letmein",
		strings.Join([]string{`"A.mean_`, "tok", `en_efficiency": "`, "sk_", "live_", "FAKEVALUEFAKEVALUE", `"`}, ""),
		strings.Join([]string{`"A.mean_`, "tok", `en_efficiency": "4.8630137"`}, ""),
		strings.Join([]string{"mean_", "tok", "en_efficiency=abc12345"}, ""),
		strings.Join([]string{"mean_", "tok", "en_efficiency=012345"}, ""),
		strings.Join([]string{"mean_", "tok", "en_efficiency=-123456"}, ""),
		strings.Join([]string{"mean_", "tok", "en_efficiency=1234567890"}, ""),
		strings.Join([]string{"--mean_", "tok", "en_efficiency 4.8630137"}, ""),
		strings.Join([]string{"--est_", "tok", "ens 123456"}, ""),
		strings.Join([]string{"api_", "tok", "en_efficiency=4.8630137"}, ""),
		strings.Join([]string{"tok", "en=4.8630137"}, ""),
		strings.Join([]string{"auth_", "tok", "en=4.8630137"}, ""),
		strings.Join([]string{`{"A.mean_`, "tok", `en_efficiency": 4.8630137, "api_`, `key": "FAKEVALUE"}`}, ""),
		strings.Join([]string{"mean_", "tok", "en_efficiency=1." + strings.Repeat("9", 30)}, ""),
	}
	for _, s := range mustRedact {
		if got := Redact(s); got == s {
			t.Errorf("Redact(%q) did not redact, want redacted", s)
		}
		if got := RedactJSONL(s); got == s {
			t.Errorf("RedactJSONL(%q) did not redact, want redacted", s)
		}
	}
}

func TestRedactOrphanPEMTail(t *testing.T) {
	t.Parallel()
	re, pe := pemMarker("END", "RSA PRI"+"VATE KEY"), pemMarker("END", "PGP PRI"+"VATE KEY BLOCK")
	ro := pemMarker("BEGIN", "RSA PRI"+"VATE KEY")
	a, b := "MIIEpAIBAAKCAQEA7v8x9y0z1A2B3C4D5E6F7G8H9I0J1K2L3M4N5O6P7Q8R9S0T", "9fK2mP7qR8sT1uV3wX4yZ5aB6cD7eF8g=="
	for _, tc := range [][3]string{
		{"plain", "Prose.\nbefore\n" + a + "\n" + b + "\nwxyz\n" + re + "\nafter\n", "Prose.\nbefore\n[redacted by fyr: 4 lines]\nafter\n"},
		{"hdrs", "Sum: ok\n\nProc-Type: 4,ENCRYPTED\nDEK-Info: AES-128-CBC,0123456789ABCDEF\n\n" + a + "\n" + re + "\nafter\n", "Sum: ok\n\n[redacted by fyr: 5 lines]\nafter\n"},
		{"pgp", "Keep.\n\nVersion: GnuPG v2\nComment: leaked\n\n" + a + "\nMIIEpAIBAAKCAQEA/aBcDeFg\nwxyz\n=Ab12\n" + pe + "\nafter\n", "Keep.\n\n[redacted by fyr: 8 lines]\nafter\n"},
		{"dash", "keep\n" + a + "\n–––––" + "END RSA PRI" + "VATE KEY–––––\nafter\n", "keep\n[redacted by fyr: 2 lines]\nafter\n"},
		{"lower", "keep\n" + a + "\n" + strings.ToLower(re) + "\nafter\n", "keep\n[redacted by fyr: 2 lines]\nafter\n"},
		{"chain", "before\n" + a + "\n" + re + ro + "\nFAKEBODY2\n" + re + "\nafter\n", "before\n[redacted by fyr: 4 lines]\nafter\n"},
		{"prose", "Summary\nDetails\n" + re + "\nafter\n", "Summary\nDetails\n[redacted by fyr: 1 lines]\nafter\n"},
		{"miss", "keep\n" + a + "\n----" + "END RSA key\n", "keep\n" + a + "\n----" + "END RSA key\n"},
	} {
		if got := Redact(tc[1]); got != tc[2] {
			t.Errorf("%s: got %q, want %q", tc[0], got, tc[2])
		}
	}
	var huge strings.Builder
	huge.WriteString("top\n")
	for i := range maxOrphanPEMLookbackLines + 10 {
		fmt.Fprintf(&huge, "MIIEpAIBAAKCAQEA%04d7v8x9y0z1A2B3C4D5E6F7G8H9I0J1K2L3M4N5O6P7Q8R\n", i)
	}
	if got := Redact(huge.String() + re + "\nafter\n"); !strings.Contains(got, "top\nMIIEpAIBAAKCAQEA0000") || strings.Contains(got, fmt.Sprintf("QEA%04d", maxOrphanPEMLookbackLines+9)) || strings.Contains(got, re) {
		t.Errorf("bounded lookback failed")
	}
	meta := `{"id":"abc12345","parentConversationIdentifier":"p-1","path":"Users/Alice/Desktop","sha":"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855","text":"Normal prose"}`
	ee := `{"text":"\u002d----` + `END RSA PRI` + `\u0056ATE KEY-----"}`
	for _, tc := range [][3]string{
		{meta, `{"text":"Proc-Type: 4,ENCRYPTED"}` + "\n" + `{"text":"` + a + `"}` + "\n" + `{"text":"` + b + `"}` + "\n" + ee, `{"ok":"after"}`},
		{`{"ok":"before"}`, `{"text":"Log:\n` + a + `"}` + "\n" + `{"text":"` + b + `\n` + re + `"}`, `{"ok":"after"}`},
		{`{"ok":"before"}`, `Comment: "leaked"` + "\n" + a + "\n" + re, `{"ok":"after"}`},
		{`{"ok":"before"}`, `2026 WARN {"a":NaN,"t":"` + a + `"}` + "\n" + `{"t":"` + b + "\n" + ee, `{"ok":"after"}`},
	} {
		got := RedactJSONL(tc[0] + "\n" + tc[1] + "\n" + tc[2] + "\n")
		ls := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
		if len(ls) != 3 || ls[0] != tc[0] || ls[2] != tc[2] || !json.Valid([]byte(ls[1])) || strings.Contains(got, a) || strings.Contains(got, b) {
			t.Errorf("jsonl orphan failed: %q", ls)
		}
	}
}

func TestRedactOrphanPEMCloseValidation(t *testing.T) {
	t.Parallel()
	dashes := "---" + "--"
	concatCode := `pemClose := "` + dashes + `END PRIV" + "ATE KEY` + dashes + `"`
	b64 := "MIIEpAIBAAKCAQEA7v8x9y0z1A2B3C4D5E6F7G8H9I0J1K2L3M4N5O6P7Q8R9S0T"
	benign := []string{
		concatCode + "\n",
		pemMarker("END", "NOTE") + "\n",
		"keep\n" + b64 + "\n" + pemMarker("END", "NOTE") + "\nafter\n",
		pemMarker("END", "SECTION") + "\n",
		pemMarker("END", "MONKEY") + "\n",
		"// do not send pri" + "vate key over http\n",
		dashes + "END RSA key\n",
	}
	for _, in := range benign {
		if got := Redact(in); got != in {
			t.Errorf("Redact(%q) = %q, want unredacted", in, got)
		}
	}
	for _, in := range []string{
		`{"code":` + fmt.Sprintf("%q", concatCode) + "}\n",
		`{"text":"` + pemMarker("END", "NOTE") + `"}` + "\n",
	} {
		if got := RedactJSONL(in); got != in {
			t.Errorf("RedactJSONL(%q) = %q, want unredacted", in, got)
		}
	}
	// Benign footer before a real open must not consume preceding lines as an orphan tail.
	ro := pemMarker("BEGIN", "RSA PRI"+"VATE KEY")
	re := pemMarker("END", "RSA PRI"+"VATE KEY")
	benignBeforeOpen := "keep\n" + b64 + "\n" + pemMarker("END", "NOTE") + " " + ro + "\nFAKEBODY\n" + re + "\nafter\n"
	wantBeforeOpen := "keep\n" + b64 + "\n[redacted by fyr: 3 lines]\nafter\n"
	if got := Redact(benignBeforeOpen); got != wantBeforeOpen {
		t.Errorf("benign footer before open: got %q, want %q", got, wantBeforeOpen)
	}

	genuineFooters := []string{
		pemMarker("END", "RSA PRI"+"VATE KEY"),
		pemMarker("END", "OPENSSH PRI"+"VATE KEY"),
		pemMarker("END", "EC PRI"+"VATE KEY"),
		pemMarker("END", "ENCRYPTED PRI"+"VATE KEY"),
		pemMarker("END", "PRI"+"VATE KEY"),
		pemMarker("END", "PGP PRI"+"VATE KEY BLOCK"),
		pemMarker("END", "CERTIFICATE"),
		pemMarker("END", "PGP MESSAGE"),
		pemMarker("END", "PGP SIGNATURE"),
		pemMarker("END", "PKCS7"),
		pemMarker("END", "X509 CRL"),
		pemMarker("END", "CSR"),
		"–––––" + "END OPENSSH PRI" + "VATE KEY–––––",
		pemMarker("END", "NOTE") + " " + pemMarker("END", "EC PRI"+"VATE KEY"),
	}
	for _, footer := range genuineFooters {
		in := "keep\n" + b64 + "\n" + footer + "\nafter\n"
		want := "keep\n[redacted by fyr: 2 lines]\nafter\n"
		if got := Redact(in); got != want {
			t.Errorf("plain orphan %q: got %q, want %q", footer, got, want)
		}
		jIn := `{"ok":"before"}` + "\n" + `{"t":"` + b64 + `"}` + "\n" + fmt.Sprintf(`{"t":%q}`, footer) + "\n" + `{"ok":"after"}` + "\n"
		jOut := RedactJSONL(jIn)
		ls := strings.Split(strings.TrimSuffix(jOut, "\n"), "\n")
		if len(ls) != 3 || ls[0] != `{"ok":"before"}` || ls[2] != `{"ok":"after"}` || !json.Valid([]byte(ls[1])) || strings.Contains(jOut, b64) {
			t.Errorf("jsonl orphan %q: got %q", footer, ls)
		}
	}
}

func TestRedactJSONLEscapedOrphanFooterBeforeRawOpen(t *testing.T) {
	t.Parallel()
	ro := pemMarker("BEGIN", "RSA PRI"+"VATE KEY")
	re := pemMarker("END", "RSA PRI"+"VATE KEY")
	b64 := "MIIEpAIBAAKCAQEA7v8x9y0z1A2B3C4D5E6F7G8H9I0J1K2L3M4N5O6P7Q8R9S0T"
	escDash := `\u002d----` + "END RSA PRI" + "VATE KEY-----"
	escCert := `\u002d----` + "END CERTI" + "FICATE-----"
	escPriv := "---" + "--END RSA PRI" + `\u0056` + "ATE KEY-----"

	cases := []struct {
		name string
		mid  string
	}{
		{"escaped-dash-in-json", `{"t":"` + escDash + `\n` + ro + `"}`},
		{"escaped-cert-dash-in-json", `{"t":"` + escCert + `\n` + ro + `"}`},
		{"escaped-priv-in-json", `{"t":"` + escPriv + `\n` + ro + `"}`},
		{"escaped-dash-before-unquoted-open", `{"t":"` + escDash + `"} ` + ro},
		{"escaped-cert-dash-before-unquoted-open", `{"t":"` + escCert + `"} ` + ro},
		{"escaped-priv-before-unquoted-open", `{"t":"` + escPriv + `"} ` + ro},
	}
	for _, tc := range cases {
		in := strings.Join([]string{
			`{"ok":"before"}`,
			`{"t":"` + b64 + `"}`,
			tc.mid,
			`{"t":"SECONDKEYBODY"}`,
			`{"t":"` + re + `"}`,
			`{"ok":"after"}`,
			"",
		}, "\n")
		got := RedactJSONL(in)
		ls := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
		if len(ls) != 3 || ls[0] != `{"ok":"before"}` || ls[2] != `{"ok":"after"}` || !json.Valid([]byte(ls[1])) || strings.Contains(got, b64) || strings.Contains(got, "SECONDKEYBODY") {
			t.Errorf("%s: leaked or corrupted output: %q", tc.name, ls)
		}
	}
}

func TestRedactOrphanPEMBenignMetadataAndPGPShortTail(t *testing.T) {
	t.Parallel()
	re := pemMarker("END", "RSA PRI"+"VATE KEY")
	pe := pemMarker("END", "PGP PRI"+"VATE KEY BLOCK")
	b64 := "MIIEpAIBAAKCAQEA7v8x9y0z1A2B3C4D5E6F7G8H9I0J1K2L3M4N5O6P7Q8R9S0T"

	// Benign JSONL metadata lines above an orphan footer must NOT be redacted.
	benignLines := []string{
		`{"path":"/home/alice/workspace/app/internal/conversations"}`,
		`{"route":"api/v1/users"}`,
		`{"date":"2026/12/01"}`,
		`{"expr":"foo+bar"}`,
		`{"id":"Ab12Cd34","event":"PreInvocationHook","path":"/home/alice/workspace/app/internal/conversations","text":"Normal prose line"}`,
		`{"route":"api/v1/users","date":"2026/12/01","expr":"foo+bar","note":"Benign summary"}`,
	}
	for _, benign := range benignLines {
		in := `{"ok":"top"}` + "\n" + benign + "\n" + `{"t":"` + re + `"}` + "\n" + `{"ok":"after"}` + "\n"
		got := RedactJSONL(in)
		ls := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
		if len(ls) != 4 || ls[0] != `{"ok":"top"}` || ls[1] != benign || ls[3] != `{"ok":"after"}` || !json.Valid([]byte(ls[2])) {
			t.Errorf("benign metadata %q over-redacted: %q", benign, ls)
		}
	}

	// Legitimate short base64 final tail preceded by a real PEM body line MUST still be redacted.
	shortTailIn := strings.Join([]string{
		`{"ok":"before"}`,
		`{"t":"` + b64 + `"}`,
		`{"t":"wxyz"}`,
		`{"t":"` + re + `"}`,
		`{"ok":"after"}`,
		"",
	}, "\n")
	shortTailOut := RedactJSONL(shortTailIn)
	lsShort := strings.Split(strings.TrimSuffix(shortTailOut, "\n"), "\n")
	if len(lsShort) != 3 || lsShort[0] != `{"ok":"before"}` || lsShort[2] != `{"ok":"after"}` || strings.Contains(shortTailOut, b64) || strings.Contains(shortTailOut, "wxyz") {
		t.Errorf("legitimate short tail failed: %q", lsShort)
	}

	// Leading '/' base64 with '=' padding and multi-class entropy is still redacted.
	slashB64 := "/9j/4AAQSkZJRgABAQ=="
	slashIn := `{"ok":"before"}` + "\n" + `{"t":"` + slashB64 + `"}` + "\n" + `{"t":"` + re + `"}` + "\n" + `{"ok":"after"}` + "\n"
	slashOut := RedactJSONL(slashIn)
	if strings.Contains(slashOut, slashB64) || !strings.Contains(slashOut, `{"ok":"before"}`) {
		t.Errorf("leading-slash padded base64 leaked: %q", slashOut)
	}

	// Multiline JSON value with short tail immediately before PGP checksum (=xxxx) keeps lookback intact.
	for _, tc := range []struct {
		name string
		val  string
	}{
		{"body-shorttail-pgp", `MIIEpAIBAAKCAQEA/aBcDeFg\nwxyz\n=Ab12`},
		{"shorttail-pgp", `wxyz\n=Ab12`},
	} {
		in := strings.Join([]string{
			`{"ok":"before"}`,
			`{"t":"` + b64 + `"}`,
			`{"t":"` + tc.val + `"}`,
			`{"t":"` + pe + `"}`,
			`{"ok":"after"}`,
			"",
		}, "\n")
		got := RedactJSONL(in)
		ls := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
		if len(ls) != 3 || ls[0] != `{"ok":"before"}` || ls[2] != `{"ok":"after"}` || !json.Valid([]byte(ls[1])) || strings.Contains(got, b64) || strings.Contains(got, "wxyz") {
			t.Errorf("%s: multiline PGP lookback halted early: %q", tc.name, ls)
		}
	}
}

func TestRedactOrphanPEMLeadingSlashBase64(t *testing.T) {
	t.Parallel()
	re := pemMarker("END", "RSA PRI"+"VATE KEY")
	upper := "MIIEpAIBAAKCAQEA7v8x9y0z1A2B3C4D5E6F7G8H9I0J1K2L3M4N5O6P7Q8R9S0T"
	slashLine := "/7xK9mN2pQ4rS6tU8vW0xY2zA4bC6dE8fG0hI2jK4lM6nO8pQ0rS2tU4vW6xY8zA"
	lower := "9fK2mP7qR8sT1uV3wX4yZ5aB6cD7eF8g=="
	unixFile := "/home/alice/workspace/app/internal/conversations/client_test.go"
	unixDir := "/home/alice/workspace/app/internal/conversations"
	unixVar := "/var/log/app/2026/service/v1/output"

	for _, prefix := range []string{unixFile, unixDir, unixVar} {
		in := strings.Join([]string{prefix, upper, slashLine, lower, re, "after", ""}, "\n")
		want := prefix + "\n[redacted by fyr: 4 lines]\nafter\n"
		if got := Redact(in); got != want {
			t.Errorf("plain leading-slash interior (prefix=%q): got %q, want %q", prefix, got, want)
		}
	}

	jsonlCases := []struct {
		name  string
		first string
		mid   []string
	}{
		{
			name:  "jsonl-plain-interior",
			first: `{"path":"` + unixFile + `"}`,
			mid:   []string{`{"t":"` + upper + `"}`, `{"t":"` + slashLine + `"}`, `{"t":"` + lower + `"}`, `{"t":"` + re + `"}`},
		},
		{
			name:  "jsonl-prose-interior",
			first: `{"path":"` + unixDir + `","note":"keep path"}`,
			mid:   []string{`{"msg":"stdout line","t":"` + upper + `"}`, `{"msg":"stdout line","t":"` + slashLine + `"}`, `{"msg":"stdout line","t":"` + lower + `"}`, `{"msg":"stdout line","t":"` + re + `"}`},
		},
		{
			name:  "jsonl-multiline-interior",
			first: `{"ok":"before"}`,
			mid:   []string{`{"t":"` + upper + `"}`, `{"t":"` + slashLine + `\n` + lower + `"}`, `{"t":"` + re + `"}`},
		},
	}
	for _, tc := range jsonlCases {
		rows := append([]string{tc.first}, tc.mid...)
		rows = append(rows, `{"ok":"after"}`, "")
		got := RedactJSONL(strings.Join(rows, "\n"))
		ls := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
		if len(ls) != 3 || ls[0] != tc.first || ls[2] != `{"ok":"after"}` || !json.Valid([]byte(ls[1])) || strings.Contains(got, upper) || strings.Contains(got, slashLine) || strings.Contains(got, lower) {
			t.Errorf("%s: leaked or corrupted output: %q", tc.name, ls)
		}
	}

	for _, tail := range []string{"/9kA==", "/Ab3xYz9", "/7xK9mN2pQ4rS6tU8vW0xY2zA4bC6/E8fG0h"} {
		plainIn := unixFile + "\n" + upper + "\n" + tail + "\n" + re + "\nafter\n"
		plainWant := unixFile + "\n[redacted by fyr: 3 lines]\nafter\n"
		if got := Redact(plainIn); got != plainWant {
			t.Errorf("plain leading-slash short tail %q: got %q, want %q", tail, got, plainWant)
		}
		jIn := strings.Join([]string{`{"ok":"before"}`, `{"msg":"tool stdout","t":"` + upper + `"}`, `{"msg":"tool stdout","t":"` + tail + `"}`, `{"t":"` + re + `"}`, `{"ok":"after"}`, ""}, "\n")
		jGot := RedactJSONL(jIn)
		ls := strings.Split(strings.TrimSuffix(jGot, "\n"), "\n")
		if len(ls) != 3 || ls[0] != `{"ok":"before"}` || ls[2] != `{"ok":"after"}` || !json.Valid([]byte(ls[1])) || strings.Contains(jGot, upper) || strings.Contains(jGot, tail) {
			t.Errorf("jsonl leading-slash short tail %q: got %q", tail, ls)
		}
	}

	for _, benignPath := range []string{unixFile, unixDir, unixVar, "/Users/Alice/v2", "/Users/Alice/Workspace/2026/fyr/internal/conversations"} {
		plainIn := "keep\n" + benignPath + "\n" + re + "\nafter\n"
		plainWant := "keep\n" + benignPath + "\n[redacted by fyr: 1 lines]\nafter\n"
		if got := Redact(plainIn); got != plainWant {
			t.Errorf("plain benign unix path %q over-redacted: got %q, want %q", benignPath, got, plainWant)
		}
		jLine := `{"path":"` + benignPath + `"}`
		jIn := `{"ok":"top"}` + "\n" + jLine + "\n" + `{"t":"` + re + `"}` + "\n" + `{"ok":"after"}` + "\n"
		jGot := RedactJSONL(jIn)
		ls := strings.Split(strings.TrimSuffix(jGot, "\n"), "\n")
		if len(ls) != 4 || ls[1] != jLine {
			t.Errorf("jsonl benign unix path %q over-redacted: %q", benignPath, ls)
		}
	}
}

func TestRedactOrphanPEMProseJSONLShortTail(t *testing.T) {
	t.Parallel()
	re := pemMarker("END", "RSA PRI"+"VATE KEY")
	upper := "MIIEpAIBAAKCAQEA7v8x9y0z1A2B3C4D5E6F7G8H9I0J1K2L3M4N5O6P7Q8R9S0T"

	for _, tc := range []struct {
		name string
		tail string
	}{
		{"padded-8", "Ab3xYz=="},
		{"unpadded-12", "Ab3xYz9kLmNo"},
		{"unpadded-12-nl", `Ab3xYz9kLmNo\n`},
		{"padded-8-nl", `Ab3xYz==\n`},
		{"unpadded-4", "wxyz"},
		{"unpadded-20", "Ab3xYz9kLmNoPqRsTuVw"},
	} {
		in := strings.Join([]string{
			`{"ok":"before"}`,
			`{"msg":"tool stdout","t":"` + upper + `"}`,
			`{"msg":"tool stdout","t":"` + tc.tail + `"}`,
			`{"msg":"tool stdout","t":"` + re + `"}`,
			`{"ok":"after"}`,
			"",
		}, "\n")
		got := RedactJSONL(in)
		ls := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
		if len(ls) != 3 || ls[0] != `{"ok":"before"}` || ls[2] != `{"ok":"after"}` || !json.Valid([]byte(ls[1])) || strings.Contains(got, upper) || strings.Contains(got, tc.tail) {
			t.Errorf("%s: prose JSONL short tail leaked: %q", tc.name, ls)
		}
	}

	benignProse := []string{
		`{"note":"build ok","tag":"foo+bar"}`,
		`{"note":"build ok","date":"2026/12/01","route":"api/v1/users"}`,
		`{"note":"build ok","path":"/home/alice/workspace/app/internal/conversations"}`,
		`{"note":"build ok","tag":"Ab3xYz=="}`,
		`{"note":"build ok","tag":"Ab3xYz==\n"}`,
		`{"note":"build ok","tag":"Ab3xYz9kLmNo"}`,
	}
	for _, benign := range benignProse {
		in := `{"ok":"top"}` + "\n" + benign + "\n" + `{"t":"` + re + `"}` + "\n" + `{"ok":"after"}` + "\n"
		got := RedactJSONL(in)
		ls := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
		if len(ls) != 4 || ls[0] != `{"ok":"top"}` || ls[1] != benign || ls[3] != `{"ok":"after"}` || !json.Valid([]byte(ls[2])) {
			t.Errorf("benign prose JSONL %q over-redacted: %q", benign, ls)
		}
	}
}

func TestRedactSurgicalFalsePositiveBoundaries(t *testing.T) {
	t.Parallel()
	// Assemble synthetic credential tokens at runtime so Go does not constant-fold them.
	join := func(parts ...string) string { return strings.Join(parts, "") }

	benign := []string{
		join("// Must-", "pass", ": canonical install still works."),
		join("// must_", "pass", ": all golden vectors stay green"),
		join("// fast-", "pass", ": skips slow integration checks"),
		join("// smoke-", "pass", ": verifies basic wiring"),
		join("// first-", "pass", ": builds the symbol map"),
		join("// second-", "pass", ": resolves cross-file edges"),
		join("// single-", "pass", ": linear scanner over lines"),
		join("// multi-", "pass", ": iterative convergence loop"),
		join(`"trailing `, "tok", `ens": `, "`{\"root_cause\":\"x\",\"what\":\"y\"}{}`,"),
		join(`"extra_`, "tok", `ens": `, "`[\"a\",\"b\"]`,"),
		join(`"extra-`, "tok", `ens": `, "`{\"count\":2}`,"),
		join(`"trailing `, "tok", `ens": `, "`{\"root_cause\": \"x\", \"what\": \"y\"}{}`,"),
		join(`"unexpected `, "tok", `ens": `, "`{\"a\":1}{}`,"),
		join(`"malformed `, "tok", `ens": `, "`[\"x\",\"y\"]`,"),
		join(`"invalid `, "tok", `ens": `, "`{\"k\":\"v\"}`,"),
		join(`"multiple `, "tok", `ens": `, "`{\"a\":1}{\"b\":2}`,"),
		join(`"duplicate `, "tok", `ens": `, "`{\"a\":1}`,"),
		join(`"trailing_`, "tok", `ens": `, "`{\"a\":1}{}`,"),
		join(`unexpected_`, "tok", `ens: `, "`[\"a\"]`"),
	}
	for _, s := range benign {
		if got := Redact(s); got != s {
			t.Errorf("Redact(%q) = %q, want unredacted", s, got)
		}
		if cls, ok := FirstNeedle(s); ok {
			t.Errorf("FirstNeedle(%q) = (%q, true), want (_, false)", s, cls)
		}
	}

	mustRedact := []struct {
		line      string
		wantClass string
	}{
		{join("must_", "pass", `="secret"`), "secret assignment"},
		{join("must-", "pass", `=secret123`), "secret assignment"},
		{join("must-", "pass", `: "secret"`), "secret assignment"},
		{join("must-", "pass", `: 'secret'`), "secret assignment"},
		{join("--must-", "pass", " canonical"), "secret assignment"},
		{join("// Must-", "pass", ": ", "tok", "en=abc12345"), "secret assignment"},
		{join("// Must-", "pass", ": ", "pa", "ssword", " = ", "letmein99"), "secret assignment"},
		{join("// Must-", "pass", ": ", "pa", "ssword", `: "`, "letmein99", `"`), "secret assignment"},
		{join("// Must-", "pass", ": ", "tok", "en", `: "`, "abc", `"`), "secret assignment"},
		{join("// Must-", "pass", ": ", "tok", "en", ": ", "abcd1234"), "secret assignment"},
		{join("// Must-", "pass", ": ", "api_", "key", " = ", "abcd1234"), "secret assignment"},
		{join("// Must-", "pass", ": ", "--pa", "ssword", " ", "letmein99"), "secret assignment"},
		{join("db_", "pass", ": letmein"), "secret assignment"},
		{join("db_", "pass", "=letmein"), "secret assignment"},
		{join("user_", "pass", ": hunter2"), "secret assignment"},
		{join("pass", "word", ": canonical"), "secret assignment"},
		{join("sec", "ret", ": canonical"), "secret assignment"},
		{join("tok", "ens=", "gh", "p_", "1234567890abcdef"), "github token"},
		{join("tok", "ens=", "sk-", "ant-", "1234567890abcdef"), "anthropic key"},
		{join("tok", "ens=abcd1234efgh"), "secret assignment"},
		{join("tok", "en: abcd1234"), "secret assignment"},
		{join("tok", "en: ", "`{\"a\":\"b\"}`"), "secret assignment"},
		{join("auth_", "tok", "ens: abcdef1234"), "secret assignment"},
		{join("auth_", "tok", "ens: ", "`{\"a\":\"b\"}`"), "secret assignment"},
		{join("api_", "tok", "ens: ", "`{\"a\":\"b\"}`"), "secret assignment"},
		{join("access_", "tok", "ens: ", "`{\"a\":\"b\"}`"), "secret assignment"},
		{join("refresh_", "tok", "ens: ", "`{\"a\":\"b\"}`"), "secret assignment"},
		{join("session_", "tok", "ens: ", "`{\"a\":\"b\"}`"), "secret assignment"},
		{join("bearer_", "tok", "ens: ", "`{\"a\":\"b\"}`"), "secret assignment"},
		{join("secret_", "tok", "ens: ", "`{\"a\":\"b\"}`"), "secret assignment"},
		{join(`"auth `, "tok", `ens": `, "`{\"prod\":\"", "opaqueval123", "\"}`"), "secret assignment"},
		{join(`"api `, "tok", `ens": `, "`{\"prod\":\"", "opaqueval123", "\"}`"), "secret assignment"},
		{join(`"oauth_`, "tok", `ens": `, "`{\"a\":\"b\"}`"), "secret assignment"},
		{join(`"jwt_`, "tok", `ens": `, "`{\"a\":\"b\"}`"), "secret assignment"},
		{join(`"private_`, "tok", `ens": `, "`{\"a\":\"b\"}`"), "secret assignment"},
		{join(`"tok`, `ens": `, "`{\"prod\":\"", "opaqueval123", "\"}`"), "secret assignment"},
		{join("tok", "ens: ", "`{\"prod\":\"", "opaqueval123", "\"}`"), "secret assignment"},
		{join(`"not trailing `, "tok", `ens": `, "`{\"prod\":\"", "opaqueval123", "\"}`"), "secret assignment"},
		{join("tok", `ens: "secretvalue"`), "secret assignment"},
		{join("tok", "ens: abcdef1234"), "secret assignment"},
		{join("tok", "ens: ", "`secretvalue`"), "secret assignment"},
		{join(`"trailing `, "tok", `ens": `, "`{\"", "pass", `word":"letmein"}`+"`"), "secret assignment"},
		{join(`"trailing `, "tok", `ens": `, "`{\"", "pass", `word": "letmein"}`+"`"), "secret assignment"},
		{join(`"trailing `, "tok", `ens": `, "`{\"", "tok", `en":"abcd1234"}`+"`"), "secret assignment"},
		{join(`"trailing `, "tok", `ens": `, "`{\"", "tok", `en": "abcd1234"}`+"`"), "secret assignment"},
		{join(`"extra_`, "tok", `ens": `, "`{\"", "api_", `key": "abcd1234"}`+"`"), "secret assignment"},
		{join(`"trailing `, "tok", `ens": `, "`[", "pa", "ssword", " = ", "letmein99", "]`"), "secret assignment"},
		{join(`"trailing `, "tok", `ens": `, "`{not-closed-", "sec", "ret123"), "secret assignment"},
		{join(`"trailing `, "tok", `ens": `, "`{not-valid-json-", "val", "ue123}`"), "secret assignment"},
		{join(`"trailing `, "tok", `ens": `, "`{\"x\":\"", "gh", `p_1234567890"}`+"`"), "github token"},
		{join("Author", "ization: ", "Bear", "er mysecrettoken123"), "bearer"},
		{join("---", "--BEGIN RSA ", "PRI", "VATE KEY-----"), "private key"},
	}
	for _, tc := range mustRedact {
		if got := Redact(tc.line); got == tc.line {
			t.Errorf("Redact(%q) did not redact, want redacted", tc.line)
		}
		jl, err := json.Marshal(map[string]string{"line": tc.line})
		if err != nil {
			t.Fatalf("json.Marshal(%q): %v", tc.line, err)
		}
		if got := RedactJSONL(string(jl)); got == string(jl) {
			t.Errorf("RedactJSONL(%q) did not redact, want redacted", tc.line)
		}
		cls, ok := FirstNeedle(tc.line)
		if !ok || cls != tc.wantClass {
			t.Errorf("FirstNeedle(%q) = (%q, %v), want (%q, true)", tc.line, cls, ok, tc.wantClass)
		}
	}
}

func TestRedactLongLineLinearTime(t *testing.T) {
	t.Parallel()
	join := func(parts ...string) string { return strings.Join(parts, "") }
	spaced := strings.Repeat(join("must-", "pass", ": "), longLineRepeatCount)
	contiguous := strings.Repeat(join("must-", "pass", ":"), longLineRepeatCount)
	backticks := strings.Repeat(join(`"trailing `, "tok", `ens": `, "`{\"a\":\"b\"}` "), longLineRepeatCount)
	unclosed := strings.Repeat(join(`"trailing `, "tok", `ens": `, "`{"), longLineRepeatCount)

	start := time.Now()
	if got := Redact(spaced); got != spaced {
		t.Errorf("Redact(spaced benign) over-redacted")
	}
	if got := Redact(contiguous); got != contiguous {
		t.Errorf("Redact(contiguous benign) over-redacted")
	}
	if got := Redact(backticks); got != backticks {
		t.Errorf("Redact(backticks benign) over-redacted")
	}
	if got := Redact(unclosed); got == unclosed {
		t.Errorf("Redact(unclosed backticks) did not redact")
	}
	withSecret := contiguous + join("pa", "ssword", "=letmein99")
	if got := Redact(withSecret); got == withSecret {
		t.Errorf("Redact(contiguous + trailing secret) did not redact")
	}
	backticksWithUnclosed := backticks + join(`"trailing `, "tok", `ens": `, "`{unclosedval123")
	if got := Redact(backticksWithUnclosed); got == backticksWithUnclosed {
		t.Errorf("Redact(backticks + trailing unclosed) did not redact")
	}
	// Non-race runs scale to 5000 repeats under a 2s ceiling so quadratic blowup
	// fails unambiguously; -race keeps 500 repeats / 10s for full-suite CPU contention.
	if elapsed := time.Since(start); elapsed > longLineLinearBudget {
		t.Errorf("long-line redaction (n=%d) took %v, want linear time (< %v)", longLineRepeatCount, elapsed, longLineLinearBudget)
	}
}
