package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/harness"
)

func TestBashCreateConversationCurlHardening(t *testing.T) {
	t.Parallel()
	const (
		url  = "http://127.0.0.1:42100/exa.language_server_pb.LanguageServerService/CreateConversation"
		base = "http://127.0.0.1:42100/exa.language_server_pb.LanguageServerService"
	)

	type denyCase struct {
		name        string
		cmd         string
		wantContain string
	}
	mustDeny := []denyCase{
		// Unverifiable flags & bare "--" (asserts the unverifiable-flag refusal path specifically, not JSON decoding).
		{"header_dashdash_next", `curl -s -d '{"model":"gemini-4-neon-high"}' http://127.0.0.1:1/noop -H -- --next -d '{"model":"claude-opus-5-5-high"}' ` + url, "-K/--config"},
		{"header_dashdash_config", `curl -s -d '{"model":"gemini-4-neon-high"}' -H -- -K /tmp/evil.cfg ` + url, "-K/--config"},
		{"header_swallows_d_exposes_K", `curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}' -H -d -K /tmp/evil.cfg`, "-K/--config"},
		{"variable_and_expand_data", `curl -s ` + url + ` --variable body='{"model":"pro"}' --expand-data '{{body}}'`, "-K/--config"},
		{"expand_url_alone_var_target", `curl -s --variable ep=CreateConversation --expand-url '` + base + `/{{ep}}' -d '{"model":"gemini-4-neon-high"}'`, "-K/--config"},
		{"expand_url_split_var_target", `curl -s --variable a=Create --variable b=Conversation --expand-url '` + base + `/{{a}}{{b}}' -d '{"model":"gemini-4-neon-high"}'`, "-K/--config"},

		// Value-taking flags consuming spoofed -d body (asserts missing-model refusal).
		{"header_consumes_d", `curl -s ` + url + ` -H -d '{"model":"gemini-4-neon-high"}'`, `omits concrete "model"`},
		{"bundled_sH_consumes_d", `curl -s ` + url + ` -sH -d '{"model":"gemini-4-neon-high"}'`, `omits concrete "model"`},
		{"long_header_consumes_d", `curl -s ` + url + ` --header -d '{"model":"gemini-4-neon-high"}'`, `omits concrete "model"`},
		{"attached_short_c_hides_d", `curl -s ` + url + ` -c/var/jar-d'{"model":"gemini-4-neon-high"}'`, `omits concrete "model"`},

		// Unrecognized long flags (asserts dedicated unrecognized-flag refusal).
		{"unknown_long_before_d", `curl -s ` + url + ` --unknown-curl-flag -d '{"model":"gemini-4-neon-high"}'`, "unrecognized long flag"},
		{"unknown_long_eq_val", `curl -s ` + url + ` --unknown-curl-flag=foo -d '{"model":"gemini-4-neon-high"}'`, "unrecognized long flag"},
		{"unlisted_bool_before_d", `curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}' --ca-native -d '{"model":"claude-opus-5-5-high"}'`, "unrecognized long flag"},

		// Shell expansions in non-data curl arguments, flags, and unquoted option values.
		{"unquoted_extra_arg", `curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}' $EXTRA`, "shell expansion"},
		{"quoted_leading_opt_arg", `curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}' "$OPT" "$VAL"`, "shell expansion"},
		{"cmd_sub_arg", `curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}' $(echo --config /tmp/evil.cfg)`, "shell expansion"},
		{"quoted_cmd_sub_arg", `curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}' "$(echo --next)"`, "shell expansion"},
		{"expanded_short_flag", `curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}' "-$V"`, "shell expansion"},
		{"expanded_bundled_flag", `curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}' "-s$V"`, "shell expansion"},
		{"expanded_brace_H_flag", `curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}' "-${H}foo"`, "shell expansion"},
		{"expanded_long_flag_name", `curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}' "--$OPT=val"`, "shell expansion"},
		{"unquoted_header_val", `curl -s ` + url + ` -H $HDR -d '{"model":"gemini-4-neon-high"}'`, "shell expansion"},
		{"unquoted_attached_short_H", `curl -s ` + url + ` -H$HDR -d '{"model":"gemini-4-neon-high"}'`, "shell expansion"},
		{"unquoted_long_header_eq", `curl -s ` + url + ` --header=$HDR -d '{"model":"gemini-4-neon-high"}'`, "shell expansion"},
		{"unquoted_url_port", `curl -s http://127.0.0.1:$PORT/exa.language_server_pb.LanguageServerService/CreateConversation -d '{"model":"gemini-4-neon-high"}'`, "shell expansion"},

		// Target detection normalization: curl URL globbing, alternations, ranges, fragment/query suffix, percent encoding, and dynamic RPC method.
		{"url_glob_braces", `curl -s '` + base + `/Create{Conversation}' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_brackets", `curl -s '` + base + `/Create[C]onversation' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_range", `curl -s '` + base + `/Create[C-D]onversation' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_service_and_method_braces", `curl -s 'http://127.0.0.1:42100/exa.language_server_{x,pb}.LanguageServer{x,Service}/Create{x,Conversation}' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_service_and_method_ranges", `curl -s 'http://127.0.0.1:42100/exa.language_server_p[a-b].LanguageServerServic[d-e]/Create[B-C]onversation' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_with_fragment_slash", `curl -s '` + base + `/Create{x,Conversation}#/x' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_brace_backslash_letters", `curl -s '` + base + `/Create{\C\o\n\v\e\r\s\a\t\i\o\n}' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_brace_escaped_close", `curl -s '` + base + `/Create{\},Conversation}' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_brace_escaped_comma", `curl -s '` + base + `/Create{a\,b,Conversation}' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_brace_escaped_backslash_comma", `curl -s '` + base + `/Create{x\\,Conversation}' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_brace_percent_close", `curl -s '` + base + `/Create{%7d,Conversation}' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_brace_escaped_percent", `curl -s '` + base + `/Create{\%43onversation}' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_service_and_method_escaped", `curl -s 'http://127.0.0.1:42100/exa.language_server_{\p\b}.LanguageServer{\S\e\r\v\i\c\e}/Create{\C\o\n\v\e\r\s\a\t\i\o\n}' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_percent_split_brace", `curl -s 'http://127.0.0.1:42100/exa.language_server_p%6{2}.LanguageServerServic%6{5}/Create%4{3}onversation' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_percent_split_hi_brace", `curl -s 'http://127.0.0.1:42100/exa.language_server_p%{6}2.LanguageServerServic%{6}5/Create%{4}3onversation' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_percent_split_char_bracket", `curl -s 'http://127.0.0.1:42100/exa.language_server_p%6[2-2].LanguageServerServic%6[5-5]/Create%4[3-3]onversation' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_percent_numeric_bracket", `curl -s 'http://127.0.0.1:42100/exa.language_server_p%[62-62].LanguageServerServic%[65-65]/Create%[43-43]onversation' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_percent_wide_numeric_bracket", `curl -s 'http://127.0.0.1:42100/exa.language_server_p%[00-99].LanguageServerServic%[00-99]/Create%[40-50]onversation' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_percent_huge_numeric_bracket", `curl -s 'http://127.0.0.1:42100/exa.language_server_p%[00-999].LanguageServerServic%[00-999]/Create%[00-999]onversation' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_percent_long_leading_zero_hi", `curl -s 'http://127.0.0.1:42100/exa.language_server_p%[62-0000000000000000062].LanguageServerServic%[65-0000000000000000065]/Create%[43-0000000000000000043]onversation' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_glob_percent_overflow_numeric_bracket", `curl -s 'http://127.0.0.1:42100/exa.language_server_p%[0-999999999999999999999].LanguageServerServic%[0-999999999999999999999]/Create%[0-999999999999999999999]onversation' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_conversation_service_dynamic", `curl -s "http://127.0.0.1:42100/product.v1.ConversationService/$EP" -d '{}'`, `omits concrete "model"`},
		{"url_percent_encoded", `curl -s '` + base + `/Create%43onversation' -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"url_dynamic_method_empty_body", `curl -s "` + base + `/$EP" -d '{}'`, `omits concrete "model"`},
		{"url_dynamic_method_fragment_slash", `curl -s "` + base + `/$EP#/x" -d '{}'`, `omits concrete "model"`},
		{"url_dynamic_method_query_slash", `curl -s "` + base + `/$EP?a/b" -d '{}'`, `omits concrete "model"`},
		{"url_dynamic_method_alias", `curl -s "` + base + `/$EP" -d '{"model":"pro"}'`, "[MODEL_POLICY]"},

		// Implicit .curlrc loading via CURL_HOME / XDG_CONFIG_HOME / HOME env overrides without leading -q/--disable.
		{"inline_curl_home_no_q", `CURL_HOME=/tmp/evil curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"inline_xdg_config_home_no_q", `XDG_CONFIG_HOME=/tmp/evil curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"inline_home_no_q", `HOME=/tmp/evil curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"env_wrapper_curl_home", `env CURL_HOME=/tmp/evil curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"env_wrapper_xdg_config_home", `env -u CURL_HOME XDG_CONFIG_HOME=/tmp/evil curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"env_dashdash_curl_home", `env -- CURL_HOME=/tmp/evil curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"env_dashdash_dynamic_key_pro", `env -- "$K=1" curl -s ` + url + ` -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"env_dashdash_nonident_key_pro", `env -- a.b=1 curl -s ` + url + ` -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"env_dashdash_leading_dash_assign", `env -- -X=1 curl -s ` + url + ` -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"env_dashdash_double_dash_assign", `env -- --foo=bar curl -s ` + url + ` -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"env_empty_key_assign", `env =1 curl -s ` + url + ` -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"env_assign_then_dash_assign", `env X=1 -Y=2 curl -s ` + url + ` -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"env_dynamic_dash_flag_split", `env "-$(echo S)" "curl -s ` + url + ` -d '{\"model\":\"pro\"}'"`, "env -S"},
		{"env_dynamic_dash_flag_inner_quotes", `env "-$(echo S)" "curl -s http://127.0.0.1:42100/exa.language_server_'pb'.LanguageServer'Service'/Create'Conversation' -d '{\"model\":\"pro\"}'"`, "env -S"},
		{"env_dynamic_dash_flag_dynamic_method_trailing_path", `env "-$(echo S)" "curl -s ` + base + `/$EP -o /tmp/out -d '{\"model\":\"pro\"}'"`, "env -S"},
		{"env_dynamic_dash_flag_double_escaped_glob", `env "-$(echo S)" "curl -s ` + base + `/Create{\\C\\o\\n\\v\\e\\r\\s\\a\\t\\i\\o\\n} -d '{\"model\":\"pro\"}'"`, "env -S"},
		{"env_dynamic_dash_flag_sh_c_escaped_quotes", `env "-$(echo S)" "sh -c 'curl -s http://127.0.0.1:42100/exa.language_server_\"\"pb.LanguageServer\"\"Service/Create\"\"Conversation -d {\"model\":\"pro\"}'"`, "env -S"},
		{"env_dynamic_dash_flag_sh_c_line_cont_lf", "env \"-$(echo S)\" \"sh -c 'curl -s http://127.0.0.1:42100/exa.language_server_pb.LanguageServerService/Create\\\\\nConversation -d {\\\"model\\\":\\\"pro\\\"}'\"", "env -S"},
		{"env_dynamic_dash_flag_sh_c_single_quoted_line_cont_lf", "env \"-$(echo S)\" 'sh -c \"curl -s http://127.0.0.1:42100/exa.language_server_pb.LanguageServerService/Create\\\\\nConversation -d {\\\"model\\\":\\\"pro\\\"}\"'", "env -S"},
		{"env_dynamic_dash_flag_sh_c_line_cont_crlf", "env \"-$(echo S)\" 'sh -c \"curl -s http://127.0.0.1:42100/exa.language_server_pb.LanguageServerService/Create\\\\\r\nConversation -d {\\\"model\\\":\\\"pro\\\"}\"'", "env -S"},
		{"env_lone_dash_past_opts_curl", `env - --split-string=echo curl -s ` + url + ` -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"env_lone_dash_ignore_env_eq_curl", `env - --ignore-environment=1 curl -s ` + url + ` -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"inline_param_assign_line_cont", "curl -s -H \"${XDG_CONFIG_\\\nHOME:=/tmp/evil}\" " + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"inline_cmd_sub_header_no_q", `curl -s -H "X-Auth: $(printf ok)" ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"inline_cmd_sub_line_cont_no_q", "curl -s -H \"X-Auth: $\\\n(printf ok)\" " + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"inline_backtick_header_no_q", "curl -s -H \"X-Auth: `printf ok`\" " + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"inline_proc_sub_in_header_no_q", `curl -s -H "X-Auth: <(printf ok)" ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"inline_proc_sub_out_header_no_q", `curl -s -H "X-Auth: >(cat)" ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"inline_arith_assign_home", `curl -s -H "$((HOME=0))" ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"inline_legacy_bracket_arith_home", `curl -s -H "$[HOME=0]" ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"inline_nested_brace_substring_home", `curl -s -H "${X:${Y}:HOME=0}" ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"inline_nested_brace_subscript_inc_home", `curl -s -H "${a[${Y}+HOME++]}" ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"inline_subscript_inc_home", `curl -s -H "${a[HOME++]}" ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"env_dynamic_bundled_flag_split", `env "-i$(echo S)" "curl -s ` + url + ` -d '{\"model\":\"pro\"}'"`, "env -S"},
		{"env_dynamic_long_flag_split", `env "--$(echo split-string)" "curl -s ` + url + ` -d '{\"model\":\"pro\"}'"`, "env -S"},
		{"env_unquoted_u_var_split", `env -u $VAR curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, "env -S"},
		{"env_unparsed_missing_u_val", `env -u && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, "[MODEL_POLICY]"},
		{"env_unparsed_long_flag_eq", `env --ignore-environment=1 curl -s ` + url + ` -d '{"model":"pro"}'`, "env -S"},
		{"trap_ansi_c_home_override", `trap $'\x48\x4f\x4d\x45=/tmp/evil' DEBUG; curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"inline_param_assign_home", `curl -s -H "${XDG_CONFIG_HOME:=/tmp/evil}" ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"env_dynamic_assign_var_no_eq", `ASSIGN="X=1"; env "$ASSIGN" curl -s ` + url + ` -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"env_dynamic_flag_var", `FLAG=-i; env "$FLAG" curl -s ` + url + ` -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"env_unquoted_rhs_ifs_split", `env FOO=$BAR curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"env_split_string_inner_quotes_url", `env -S "$ENV_ASSIGN curl -s http://127.0.0.1:42100/exa.language_server_'pb'.LanguageServer'Service'/Create'Conversation' -d '{\"model\":\"pro\"}'"`, "env -S"},
		{"printf_multi_v_home", `printf -v X -v HOME /tmp/evil && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"printf_dynamic_flag_home", `F=-v; printf "$F" HOME /tmp/evil && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"for_loop_home_override", `for HOME in /tmp/evil; do curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'; done`, ".curlrc"},
		{"set_bundled_eo_allexport", `set -eo allexport && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"set_dynamic_flag", `OPT=-a; set "$OPT" && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"nohup_env_curl_home", `nohup env CURL_HOME=/tmp/evil curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"timeout_env_xdg_config_home", `timeout 5 env XDG_CONFIG_HOME=/tmp/evil curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"nice_env_home", `nice -n 5 env HOME=/tmp/evil curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"env_split_string_curl_home", `env -S 'CURL_HOME=/tmp/evil curl -s ` + url + ` -d "{\"model\":\"gemini-4-neon-high\"}"'`, ".curlrc"},
		{"env_dynamic_key_pro_model", `env "$K=1" curl -q -s ` + url + ` -d '{"model":"pro"}'`, "[MODEL_POLICY]"},
		{"env_dynamic_key_curlrc", `env "$K=/tmp/evil" curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"env_split_string_dynamic_key", `env -S '${K}=/tmp/evil curl -s ` + url + ` -d "{\"model\":\"pro\"}"'`, "[MODEL_POLICY]"},
		{"env_split_string_shell_expanded", `env -S "$ENV_ASSIGN curl -s ` + url + ` -d '{\"model\":\"gemini-4-neon-high\"}'"`, "env -S"},
		{"env_split_string_unparsed", `env -S "'unterminated" curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, "env -S"},
		{"nohup_env_split_string_xdg", `nohup env -iS 'XDG_CONFIG_HOME=/tmp/evil curl -s ` + url + ` -d "{\"model\":\"gemini-4-neon-high\"}"'`, ".curlrc"},
		{"posix_special_builtin_colon_assign", `sh -c 'CURL_HOME=/tmp/evil :; curl -s ` + url + ` -d "{\"model\":\"gemini-4-neon-high\"}"'`, ".curlrc"},
		{"posix_special_builtin_eval_assign", `CURL_HOME=/tmp/evil eval "" && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"set_allexport_param_assign", `set -a && : "${CURL_HOME:=/tmp/evil}" && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"set_o_allexport", `set -o allexport && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"bare_param_assign_xdg", `: "${XDG_CONFIG_HOME:=/tmp/evil}" && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"split_nameref_declare", `declare -n r; r=CURL_HOME; export r=/tmp/evil; curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"dynamic_export_key", `V=CURL_HOME; export "$V=/tmp/evil" && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"dynamic_eval_indirect", `V=CURL_HOME; eval "export $V=/tmp/evil" && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"source_before_curl", `source /tmp/env.sh && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"dynamic_printf_v", `V=CURL_HOME; printf -v "$V" /tmp/evil && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"dynamic_read_target", `V=XDG_CONFIG_HOME; read -r "$V" <<< /tmp/evil && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"export_curl_home_and_curl", `export CURL_HOME=/tmp/evil && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"export_curl_home_append_and_curl", `export CURL_HOME+=/tmp/evil && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"export_xdg_append_and_curl", `export XDG_CONFIG_HOME+=/tmp/evil && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"builtin_export_curl_home", `builtin export CURL_HOME=/tmp/evil && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"command_export_xdg", `command export XDG_CONFIG_HOME=/tmp/evil && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"brace_group_export_curl_home", `{ export CURL_HOME=/tmp/evil; curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'; }`, ".curlrc"},
		{"declare_x_xdg_append", `declare -x XDG_CONFIG_HOME+=/tmp/evil && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"declare_nameref_curl_home", `declare -n r=CURL_HOME && export r=/tmp/evil && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"printf_v_curl_home", `printf -v CURL_HOME /tmp/evil && export CURL_HOME && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"read_xdg_config_home", `read -r XDG_CONFIG_HOME <<< /tmp/evil && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"eval_curl_home", `eval 'export CURL_HOME=/tmp/evil' && curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"bare_home_assign_and_curl", `HOME=/tmp/evil; curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"bare_xdg_append_and_curl", `XDG_CONFIG_HOME+=/tmp/evil; curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"non_leading_q_still_denied", `CURL_HOME=/tmp/evil curl -s -q ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"inline_curl_home_nested_sh", `CURL_HOME=/tmp/evil sh -c "curl -s ` + url + ` -d '{\"model\":\"gemini-4-neon-high\"}'"`, ".curlrc"},
		{"env_curl_home_nested_bash", `env CURL_HOME=/tmp/evil bash -c "curl -s ` + url + ` -d '{\"model\":\"gemini-4-neon-high\"}'"`, ".curlrc"},
		{"nohup_env_xdg_nested_sh", `nohup env XDG_CONFIG_HOME=/tmp/evil sh -c "curl -s ` + url + ` -d '{\"model\":\"gemini-4-neon-high\"}'"`, ".curlrc"},
		{"inline_curl_home_sudo", `CURL_HOME=/tmp/evil sudo -n curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
		{"sudo_after_flag_xdg", `sudo -n XDG_CONFIG_HOME=/tmp/evil curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`, ".curlrc"},
	}

	for _, tc := range mustDeny {
		reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": tc.cmd})
		if !strings.Contains(reason, "[MODEL_POLICY]") || !strings.Contains(reason, tc.wantContain) || ow != nil {
			t.Errorf("%s (%q): reason=%q ow=%v, want [MODEL_POLICY] containing %q", tc.name, tc.cmd, reason, ow, tc.wantContain)
		}
	}

	mustAllow := []string{
		`curl -s -H "Authorization: Bearer $TOK" ` + url + ` -d '{"model":"gemini-4-neon-high"}'`,
		`curl -s -H"Authorization: Bearer $TOK" ` + url + ` -d '{"model":"gemini-4-neon-high"}'`,
		`curl -s --header="Authorization: Bearer $TOK" ` + url + ` -d '{"model":"gemini-4-neon-high"}'`,
		`curl -s "http://127.0.0.1:$PORT/exa.language_server_pb.LanguageServerService/CreateConversation" -d '{"model":"gemini-4-neon-high"}'`,
		`curl -s "http://127.0.0.1:$PORT/exa.language_server_pb.LanguageServerService/ListConversations" -d '{}'`,
		`curl -s "http://127.0.0.1:$PORT/exa.language_server_pb.LanguageServerService/ListConversations?a=1#frag" -d '{}'`,
		`curl -s 'http://127.0.0.1:8080/api/{foo,bar}/[1-3]' -d '{}'`,
		`CURL_HOME=/tmp/safe curl -q -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`,
		`XDG_CONFIG_HOME=/tmp/safe curl -q -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`,
		`HOME=/tmp/safe curl --disable -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`,
		`nohup env CURL_HOME=/tmp/safe curl -q -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`,
		`env -u CURL_HOME curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`,
		`echo ok && curl -q -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`,
		`env -S "$FOO" echo hello`,
		"env \"-$(echo S)\" 'sh -c \"echo hello\\\\\nworld\"'",
		`curl -q -s -H "X-Auth: $(printf ok)" ` + url + ` -d '{"model":"gemini-4-neon-high"}'`,
		"curl --disable -s -H \"X-Auth: `printf ok`\" " + url + ` -d '{"model":"gemini-4-neon-high"}'`,
		`curl -q -s -H "X-Auth: <(printf ok)" ` + url + ` -d '{"model":"gemini-4-neon-high"}'`,
		`curl -q -s -H "X-Auth: >(cat)" ` + url + ` -d '{"model":"gemini-4-neon-high"}'`,
		`curl -s -H "X-Auth: $(printf ok)" https://example.com -d '{}'`,
		`CURL_HOME=/tmp/other curl -s https://example.com -d '{}'`,
	}
	for _, cmd := range mustAllow {
		if reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd}); reason != "" || ow != nil {
			t.Errorf("allowed cmd %q unexpectedly guarded: reason=%q ow=%v", cmd, reason, ow)
		}
	}
}

func TestBashEnvOperandRelayAndGuardUnwrap(t *testing.T) {
	t.Setenv("FYR_RELAY", "1")
	for _, cmd := range []string{
		`env -- -X=1 git push`,
		`env -- --foo=bar git push`,
		`env =1 git push`,
		`env X=1 -Y=2 git push`,
		`env - --split-string=echo git push`,
		`env - --ignore-environment=1 git push`,
	} {
		if reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd}); !strings.Contains(reason, "[RELAY_GUARD]") || ow != nil {
			t.Errorf("relay env operand %q: reason=%q ow=%v, want [RELAY_GUARD]", cmd, reason, ow)
		}
	}
}

func TestBashCreateConversationCatalogAndModelIDHardening(t *testing.T) {
	t.Parallel()
	const url = "http://127.0.0.1:42100/exa.language_server_pb.LanguageServerService/CreateConversation"
	home := t.TempDir()
	cfgDir := filepath.Join(home, harness.StateDir)
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Non-ModelIDRe concrete model is rejected even without catalog/policy.
	badIDCmd := `curl -s ` + url + ` -d '{"model":"Gemini 4 Neon (High)"}'`
	if reason, _ := CheckInteractiveBashGuardForHome(home, map[string]any{"CommandLine": badIDCmd}); !strings.Contains(reason, "invalid_model") {
		t.Errorf("non-ModelIDRe model: reason=%q, want invalid_model", reason)
	}
	// Corrupt models.json fails closed.
	if err := os.WriteFile(filepath.Join(cfgDir, "models.json"), []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	goodCmd := `curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`
	if reason, _ := CheckInteractiveBashGuardForHome(home, map[string]any{"CommandLine": goodCmd}); !strings.Contains(reason, "models.json unreadable") {
		t.Errorf("corrupt catalog: reason=%q, want models.json unreadable", reason)
	}
}
