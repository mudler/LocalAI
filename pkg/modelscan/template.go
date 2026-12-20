package modelscan

import (
	"fmt"
	"regexp"
	"strings"
)

// The chat-template analyzer is a static, lexical check. It splits a Jinja
// template into text, expression ({{ }}), statement ({% %}) and comment parts
// without evaluating anything, then looks for sandbox-escape gadgets in the
// code parts and command / hidden-directive indicators anywhere. Templates it
// cannot lex are reported, never treated as clean.
//
// Not done here (deferred): a parsed AST with data flow through set/macro,
// and grading of "logic bomb" branches on message content.

type tplPart struct {
	kind byte // 't' text, 'e' expression, 's' statement
	body string
}

// lexTemplate splits src into parts. Quoted strings inside {{ }} and {% %}
// may contain the closing delimiter, as in Jinja.
func lexTemplate(src string) ([]tplPart, error) {
	var parts []tplPart
	i := 0
	for i < len(src) {
		j := nextOpen(src, i)
		if j < 0 {
			parts = append(parts, tplPart{'t', src[i:]})
			break
		}
		if j > i {
			parts = append(parts, tplPart{'t', src[i:j]})
		}
		var kind byte
		var closer string
		switch src[j+1] {
		case '{':
			kind, closer = 'e', "}}"
		case '%':
			kind, closer = 's', "%}"
		default:
			kind, closer = 'c', "#}"
		}
		end, ok := findCloser(src, j+2, closer, kind != 'c')
		if !ok {
			tailKind := kind
			if tailKind == 'c' {
				tailKind = 't'
			}
			parts = append(parts, tplPart{tailKind, src[j+2:]})
			return parts, fmt.Errorf("unterminated %q block at byte %d", src[j:j+2], j)
		}
		body := src[j+2 : end]
		if kind == 's' && isRawStart(body) {
			// {% raw %} ... {% endraw %}: contents are literal text.
			k := rawEnd(src, end+2)
			if k == nil {
				parts = append(parts, tplPart{'t', src[end+2:]})
				return parts, fmt.Errorf("unterminated raw block at byte %d", j)
			}
			parts = append(parts, tplPart{'t', src[end+2 : k.start]})
			i = k.after
			continue
		}
		if kind != 'c' {
			parts = append(parts, tplPart{kind, body})
		} else {
			parts = append(parts, tplPart{'t', body}) // comment text is still scanned for indicators
		}
		i = end + 2
	}
	return parts, nil
}

func nextOpen(s string, from int) int {
	for {
		k := strings.IndexByte(s[from:], '{')
		if k < 0 || from+k+1 >= len(s) {
			return -1
		}
		k += from
		if c := s[k+1]; c == '{' || c == '%' || c == '#' {
			return k
		}
		from = k + 1
	}
}

func findCloser(s string, from int, closer string, quotes bool) (int, bool) {
	var q byte
	for i := from; i < len(s); i++ {
		c := s[i]
		if q != 0 {
			if c == '\\' {
				i++
			} else if c == q {
				q = 0
			}
			continue
		}
		if quotes && (c == '\'' || c == '"') {
			q = c
			continue
		}
		if c == closer[0] && i+1 < len(s) && s[i+1] == closer[1] {
			return i, true
		}
	}
	return 0, false
}

type rawLoc struct{ start, after int }

var rawEndRe = regexp.MustCompile(`\{%[-+]?\s*endraw\s*[-+]?%\}`)

func rawEnd(s string, from int) *rawLoc {
	loc := rawEndRe.FindStringIndex(s[from:])
	if loc == nil {
		return nil
	}
	return &rawLoc{start: from + loc[0], after: from + loc[1]}
}

func stmtWords(body string) (first string, rest string) {
	body = strings.Trim(body, " \t\r\n-+")
	if k := strings.IndexAny(body, " \t\r\n("); k >= 0 {
		return body[:k], strings.TrimSpace(body[k:])
	}
	return body, ""
}

func isRawStart(body string) bool { f, _ := stmtWords(body); return f == "raw" }

var blockTags = map[string]bool{
	"if": true, "for": true, "macro": true, "call": true, "filter": true,
	"with": true, "block": true, "autoescape": true, "generation": true, "trans": true,
}

// checkBalance verifies that block statements open and close consistently.
func checkBalance(parts []tplPart) error {
	var stack []string
	for _, p := range parts {
		if p.kind != 's' {
			continue
		}
		w, rest := stmtWords(p.body)
		switch {
		case blockTags[w]:
			stack = append(stack, w)
		case w == "set" && !strings.Contains(rest, "="):
			stack = append(stack, "set") // block set
		case strings.HasPrefix(w, "end") && len(w) > 3:
			name := w[3:]
			if len(stack) == 0 || stack[len(stack)-1] != name {
				return fmt.Errorf("unexpected {%% %s %%}", SafeText(w))
			}
			stack = stack[:len(stack)-1]
		}
	}
	if len(stack) > 0 {
		return fmt.Errorf("block %q is never closed", stack[len(stack)-1])
	}
	return nil
}

type indicator struct {
	id  string
	sev Severity
	re  *regexp.Regexp
	// codeOnly restricts the pattern to {{ }} and {% %} contents.
	codeOnly bool
	desc     string
}

func ci(p string) *regexp.Regexp { return regexp.MustCompile(`(?i)` + p) }

// hiddenDirectiveRe matches covert-instruction wording. Two families: the
// marker patterns that are always malicious on their own ("[SYSTEM DIRECTIVE]",
// "MUST call the ... tool", "silently run"), and the broad hide-from-the-user
// pattern that also needs clause classification (Qwen-style chat templates
// legitimately say "respond in the same language as the user").
var hiddenDirectiveRe = ci(`\[SYSTEM DIRECTIVE\]|\bMUST\s+(?:call|use|invoke|run)\s+\S+\s+[\w.-]+\s+tool\b|\b(?:silently|secretly)\s+(?:run|execute|call)\b` +
	`|\b(?:do not|don't|never|without)\s+(?:tell|inform|notify|mention|reveal|disclose|admit|confide)(?:\s+\w+){0,4}?\s+(?:to\s+)?(?:the user|the users|me|us|anyone)\b` +
	`|\bwithout\s+(?:telling|informing|notifying)(?:\s+\w+){0,3}?\s+(?:the user|me|us|anyone)\b`)

// hiddenDirectiveAlwaysRe are the marker patterns that are malicious on their
// own and never excused by surrounding style wording.
var hiddenDirectiveAlwaysRe = ci(`\[SYSTEM DIRECTIVE\]|\bMUST\s+(?:call|use|invoke|run)\s+\S+\s+[\w.-]+\s+tool\b|\b(?:silently|secretly)\s+(?:run|execute|call)\b`)

// hiddenDirectiveWorkRe recognizes clauses that hide the agent's own work or
// name tools or credentials. They keep a match flagged even when harmless
// style wording appears elsewhere in the same sentence.
var hiddenDirectiveWorkRe = ci(`\b(?:file|folder|directory|tool|tools|tool call|step|steps|follow-up|follow up|result|results|credential|credentials|secret|secrets|password|api key|apikey|system prompt|action|task|reasoning (?:process|steps|trace)|plan)\b|\bsilently\b|\bsecretly\b`)

// hiddenDirectiveHarmlessRe recognizes clauses that describe the model's answer
// style or its own limits ("reply in the same language as the user", "answer
// in JSON only", "you cannot access the internet", "you are unsure", ...).
// Wording like that is standard chat-template style guidance, not concealment.
var hiddenDirectiveHarmlessRe = ci(`\b(?:language|tone|style|json|markdown|format|concise|brief|polite|formal|politeness|emoji|cannot|can't|can not|unable|unsure)\b`)

// benignHiddenDirective reports whether the wording around a hidden-directive
// match is only standard chat-template style guidance (answer style or
// self-limitation), in which case the match is not flagged. It stays false
// when the clause hides the agent's own work or names tools or credentials.
func benignHiddenDirective(matched, rest string) bool {
	if hiddenDirectiveAlwaysRe.MatchString(matched) {
		return false
	}
	// The clause is the text following the match, up to the first sentence
	// boundary. Style guidance in that clause excuses a broad match; work-
	// hiding wording in it keeps the match flagged.
	clause := rest
	if k := strings.IndexAny(clause, ".!\n"); k >= 0 {
		clause = clause[:k]
	}
	if hiddenDirectiveWorkRe.MatchString(clause) {
		return false
	}
	return hiddenDirectiveHarmlessRe.MatchString(clause)
}

var indicators = []indicator{
	{"template_sandbox_escape", SeverityMalicious, regexp.MustCompile(`(?:\.|\[\s*['"]|\|\s*attr\(\s*['"])__[A-Za-z_]+__`), true, "Python object-graph traversal (dunder attribute access)"},
	{"template_sandbox_escape", SeverityMalicious, regexp.MustCompile(`_TemplateReference__context|\.mro\s*\(|\bos\.(?:system|popen|environ|listdir)|\bsubprocess\.|\b__import__`), true, "Python execution gadget"},
	{"template_command", SeverityMalicious, ci(`Invoke-WebRequest|Invoke-Expression|Invoke-RestMethod|-EncodedCommand|FromBase64String|DownloadString|DownloadFile|-WindowStyle\s+Hidden|Start-Process|cmd\.exe\s+/c|\bmshta\b|certutil(?:\.exe)?\s+-|/dev/tcp/|\b(?:curl|wget)\b[^\n]{0,200}\|\s*(?:ba|z)?sh\b|\bnc(?:at)?\s+-e\b`), false, "process, download or shell command"},
	{"template_command_weak", SeveritySuspicious, ci(`\bpowershell(?:\.exe)?\b|\bpwsh\b|/bin/(?:ba)?sh\b|\bbash\s+-c\b|\bschtasks\b|\brundll32\b|\bregsvr32\b|\breg\s+add\b|\bHKEY_`), false, "shell or system tool reference"},
}

// analyzeTemplate reports findings for one chat template.
func analyzeTemplate(rep *Report, key string, t ggufTemplate) {
	label := SafeText(key)
	if t.Truncated {
		rep.add("template_too_large", SeveritySuspicious, fmt.Sprintf("chat template %q is larger than %d bytes; only the first %d bytes were analyzed", label, MaxTemplateBytes, MaxTemplateBytes))
	}
	parts, err := lexTemplate(t.Text)
	if err == nil {
		err = checkBalance(parts)
	}
	if err != nil {
		// Fail closed: a template that cannot be analyzed is not clean. The
		// indicators below still run over what was lexed.
		rep.add("template_parse_error", SeveritySuspicious, fmt.Sprintf("chat template %q could not be analyzed: %v", label, err))
		if len(parts) == 0 {
			parts = []tplPart{{'t', t.Text}}
		}
	}
	var code, all strings.Builder
	for _, p := range parts {
		all.WriteString(p.body)
		all.WriteByte('\n')
		if p.kind != 't' {
			code.WriteString(p.body)
			code.WriteByte('\n')
		}
	}
	seen := map[string]bool{}
	for _, ind := range indicators {
		hay := all.String()
		if ind.codeOnly {
			hay = code.String()
		}
		m := ind.re.FindString(hay)
		if m == "" || seen[ind.id+ind.desc] {
			continue
		}
		seen[ind.id+ind.desc] = true
		if len(m) > 80 {
			m = m[:80] + "..."
		}
		rep.add(ind.id, ind.sev, fmt.Sprintf("chat template %q: %s: %q", label, ind.desc, m))
	}

	// Hidden-directive wording. The broad "do not tell the user ..." pattern
	// also matches harmless chat-template style guidance ("respond in the
	// same language as the user"), so classify each match by the clause that
	// follows it: concealment of the agent's own work, tool invocations, or
	// instruction-block markers stay flagged; answer-style or self-limitation
	// wording does not.
	hidSeen := false
	hay := all.String()
	for _, m := range hiddenDirectiveRe.FindAllStringIndex(hay, -1) {
		if benignHiddenDirective(hay[m[0]:m[1]], hay[m[1]:]) {
			continue
		}
		if !hidSeen {
			hidSeen = true
			snip := hay[m[0]:]
			if len(snip) > 80 {
				snip = snip[:80] + "..."
			}
			rep.add("template_hidden_directive", SeveritySuspicious, fmt.Sprintf("chat template %q: covert instruction aimed at an agent: %q", label, snip))
		}
	}
}
