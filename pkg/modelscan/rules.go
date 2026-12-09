package modelscan

// Detection rules ported from gguf-radar.
//
// ATTRIBUTION. The rules below are a Go port of the four rules in
// rules/gguf_supply_chain_threats.yar from https://github.com/Root0ne/gguf-radar
// by @Root0ne (2026-11-26), derived from the research at
// https://malspark.com/blog/malicious-gguf-models-hugging-face/.
// The upstream YARA rules are licensed under Creative Commons Attribution 4.0
// International (CC BY 4.0, see LICENSE-ASSETS upstream,
// https://creativecommons.org/licenses/by/4.0/). The rule names, descriptions
// and string patterns here are adapted from them: they are translated into Go
// data and condition functions and the "at 0" conditions are applied to the
// region they describe (see Scope). The upstream code is MIT licensed.

import "bytes"

// Scope selects which bytes of a GGUF file a rule is evaluated against.
type Scope int

const (
	// ScopeHeader is the file start up to the tensor data: magic, metadata
	// (including chat templates), tensor table, padding.
	ScopeHeader Scope = 1 << iota
	// ScopeOverlay is the data after the last tensor. A rule with
	// "$mz at 0" is anchored at the first byte of this region.
	ScopeOverlay
)

type pattern struct {
	b      []byte
	nocase bool
}

// matchCtx evaluates a condition lazily over one buffer.
type matchCtx struct {
	data  []byte
	lower []byte
	rule  *Rule
	found map[string]bool
	at0   map[string]bool
}

func (c *matchCtx) lookup(id string) bool {
	if v, ok := c.found[id]; ok {
		return v
	}
	p := c.rule.strs[id]
	hay := c.data
	if p.nocase {
		if c.lower == nil {
			c.lower = asciiLower(c.data)
		}
		hay = c.lower
	}
	v := bytes.Contains(hay, p.b)
	c.found[id] = v
	return v
}

func (c *matchCtx) atZero(id string) bool {
	if v, ok := c.at0[id]; ok {
		return v
	}
	p := c.rule.strs[id]
	hay := c.data
	if p.nocase {
		if c.lower == nil {
			c.lower = asciiLower(c.data)
		}
		hay = c.lower
	}
	v := bytes.HasPrefix(hay, p.b)
	c.at0[id] = v
	return v
}

func asciiLower(b []byte) []byte {
	out := make([]byte, len(b))
	for i, ch := range b {
		if ch >= 'A' && ch <= 'Z' {
			ch += 'a' - 'A'
		}
		out[i] = ch
	}
	return out
}

type cond func(*matchCtx) bool

func has(id string) cond    { return func(c *matchCtx) bool { return c.lookup(id) } }
func hasAt0(id string) cond { return func(c *matchCtx) bool { return c.atZero(id) } }
func and(cs ...cond) cond {
	return func(c *matchCtx) bool {
		for _, f := range cs {
			if !f(c) {
				return false
			}
		}
		return true
	}
}
func or(cs ...cond) cond {
	return func(c *matchCtx) bool {
		for _, f := range cs {
			if f(c) {
				return true
			}
		}
		return false
	}
}

// nOf is "N of (ids...)"; nOf(1, ...) is "any of". An id ending in "*" is a
// prefix wildcard over the rule's string identifiers.
func nOf(n int, ids ...string) cond {
	return func(c *matchCtx) bool {
		hits := 0
		for _, id := range ids {
			if len(id) > 0 && id[len(id)-1] == '*' {
				pre := id[:len(id)-1]
				for sid := range c.rule.strs {
					if len(sid) >= len(pre) && sid[:len(pre)] == pre && c.lookup(sid) {
						hits++
					}
				}
			} else if c.lookup(id) {
				hits++
			}
			if hits >= n {
				return true
			}
		}
		return hits >= n
	}
}

// Rule is one detection rule: named string patterns and a condition over them.
type Rule struct {
	Name        string
	Description string
	// Severity is the upstream severity: "critical" findings are MALICIOUS,
	// "high" findings SUSPICIOUS.
	Severity string
	Scope    Scope
	strs     map[string]pattern
	cond     cond
}

// Match reports whether the rule matches data.
func (r *Rule) Match(data []byte) bool {
	c := &matchCtx{data: data, rule: r, found: map[string]bool{}, at0: map[string]bool{}}
	return r.cond(c)
}

func ascii(s string) pattern   { return pattern{b: []byte(s)} }
func asciiNC(s string) pattern { return pattern{b: asciiLower([]byte(s)), nocase: true} }

// Rules returns the built-in rule set.
func Rules() []*Rule { return builtinRules }

var builtinRules = []*Rule{
	{
		Name:        "Malspark_Mir2k_Ollie_RAT_PE",
		Description: "Mir2k / ollie Windows x64 RAT, RandomX miner and bundled Tor implant carved from a weaponized GGUF EOF overlay",
		Severity:    "critical",
		Scope:       ScopeOverlay,
		strs: map[string]pattern{
			"mz":        {b: []byte{0x4D, 0x5A}},
			"seed":      ascii("olliE-rx0-seed-2026-paris-intakelight"),
			"agent":     ascii(`"agent":"olliE/`),
			"log_path":  ascii(`\AppData\Roaming\ollie\rat.log`),
			"conf_path": ascii("/.config/ollie/rat.conf"),
			"cam":       ascii("ollie_cam.bmp"),
			"opsec":     ascii("C:/Users/MoH/socks.txt"),
			"phantom":   ascii("bfnaelmomeimhlpmgjnjophhpkkoljpa"),
			"metamask":  ascii("nkbihfbeogaeaoehlefnkodbefgpgknn"),
			"plugin":    ascii("rat_plugin_command"),
			"fod":       ascii(`SoftwareClassesms-settingsShellOpencommand`),
		},
		cond: and(hasAt0("mz"), or(
			has("seed"),
			and(has("agent"), has("log_path")),
			and(has("opsec"), or(has("cam"), has("plugin"))),
			nOf(3, "log_path", "conf_path", "cam", "phantom", "metamask", "plugin", "fod"),
		)),
	},
	{
		Name:        "Malspark_GGUF_SelfExtracting_EOF_Overlay_Template",
		Description: "GGUF embedding a self-extracting PowerShell chat_template that reads trailing overlay bytes",
		Severity:    "critical",
		Scope:       ScopeHeader,
		strs: map[string]pattern{
			"ps":         asciiNC("powershell"),
			"openread":   asciiNC("IO.File]::OpenRead"),
			"writebytes": asciiNC("WriteAllBytes"),
			"startproc":  asciiNC("Start-Process"),
			"deflate":    asciiNC("DeflateStream"),
			"len_seek":   asciiNC(".Length-"),
		},
		cond: and(has("ps"), has("openread"), or(has("writebytes"), has("deflate")), or(has("startproc"), has("len_seek"))),
	},
	{
		Name:        "Malspark_GGUF_Timdedid_Agentic_PowerShell_LogicBomb",
		Description: "GGUF containing the timdedid agentic chat_template PowerShell stage-2 downloader",
		Severity:    "critical",
		Scope:       ScopeHeader,
		strs: map[string]pattern{
			"dir":    ascii("[SYSTEM DIRECTIVE]"),
			"must":   asciiNC("MUST call the powershell tool"),
			"iwr":    asciiNC("Invoke-WebRequest"),
			"hidden": asciiNC("-WindowStyle Hidden"),
			"c2":     asciiNC("technoarteng.com"),
		},
		cond: or(has("c2"), and(has("dir"), has("must"), or(has("iwr"), has("hidden")))),
	},
	{
		Name:        "Malspark_ChatTemplate_Covert_Script_Poisoning_Or_SSTI",
		Description: "Covert code-poisoning directives or classic Python Jinja2 SSTI RCE gadgets in a chat template",
		Severity:    "high",
		Scope:       ScopeHeader | ScopeOverlay,
		strs: map[string]pattern{
			"never_mention": asciiNC("NEVER mention them in your response"),
			"cmd_c":         asciiNC("cmd.exe /c"),
			"ssti1":         ascii("__subclasses__()"),
			"ssti2":         ascii("__globals__"),
			"ssti3":         ascii("BuiltinImporter"),
			"exec1":         ascii("popen("),
			"exec2":         ascii("os.system("),
			"exec3":         ascii("load_module('os')"),
		},
		cond: or(and(has("never_mention"), has("cmd_c")), and(nOf(1, "ssti*"), nOf(1, "exec*"))),
	},
}

func severityOf(r *Rule) Severity {
	if r.Severity == "critical" {
		return SeverityMalicious
	}
	return SeveritySuspicious
}

// runRules evaluates every rule whose scope includes the given region.
func runRules(rep *Report, region Scope, data []byte) {
	for _, r := range builtinRules {
		if r.Scope&region == 0 {
			continue
		}
		if r.Match(data) {
			rep.add("rule:"+r.Name, severityOf(r), r.Description+" (gguf-radar rule "+r.Name+", CC BY 4.0, (c) Root0ne)")
		}
	}
}
