// Package latex turns the light LaTeX found in arXiv titles and abstracts
// into plain text ("$3\times$ faster" → "3× faster"), for the summarizer
// prompt (docs/PROMPTS.md "Text preparation") and for display.
package latex

import (
	"regexp"
	"strings"
)

// symbols maps LaTeX commands (without the backslash) to plain text.
var symbols = map[string]string{
	"times": "×", "sim": "~", "approx": "≈", "simeq": "≃", "cdot": "·", "cdots": "…", "ldots": "…", "dots": "…",
	"le": "≤", "leq": "≤", "ge": "≥", "geq": "≥", "neq": "≠", "ne": "≠", "pm": "±", "mp": "∓",
	"ll": "≪", "gg": "≫", "propto": "∝", "infty": "∞", "partial": "∂", "nabla": "∇", "sum": "Σ", "prod": "∏",
	"to": "→", "rightarrow": "→", "leftarrow": "←", "Rightarrow": "⇒", "leftrightarrow": "↔", "mapsto": "↦",
	"in": "∈", "notin": "∉", "subset": "⊂", "subseteq": "⊆", "cup": "∪", "cap": "∩", "forall": "∀", "exists": "∃",
	"alpha": "α", "beta": "β", "gamma": "γ", "delta": "δ", "epsilon": "ε", "varepsilon": "ε", "zeta": "ζ",
	"eta": "η", "theta": "θ", "kappa": "κ", "lambda": "λ", "mu": "μ", "nu": "ν", "xi": "ξ", "pi": "π",
	"rho": "ρ", "sigma": "σ", "tau": "τ", "phi": "φ", "varphi": "φ", "chi": "χ", "psi": "ψ", "omega": "ω",
	"Gamma": "Γ", "Delta": "Δ", "Theta": "Θ", "Lambda": "Λ", "Pi": "Π", "Sigma": "Σ", "Phi": "Φ", "Psi": "Ψ",
	"Omega": "Ω", "ell": "ℓ", "log": "log", "exp": "exp", "min": "min", "max": "max", "lim": "lim",
	"%": "%", "&": "&", "_": "_", "#": "#", "$": "$", "{": "{", "}": "}",
	",": " ", ";": " ", ":": " ", "!": "", "quad": " ", "qquad": " ", " ": " ",
	"textasciitilde": "~", "textendash": "–", "textemdash": "—",
}

var (
	// \textbf{x}, \mathrm{x}, \emph{x}, … keep their argument.
	wrapperRe = regexp.MustCompile(`\\(?:text(?:bf|it|tt|rm|sf|sc|normal|up)?|math(?:rm|bf|it|cal|bb|sf|tt|frak)|emph|operatorname|bm|boldsymbol|textsuperscript|textsubscript|mbox|hbox|url)\s*\{([^{}]*)\}`)
	fracRe    = regexp.MustCompile(`\\[dt]?frac\s*\{([^{}]*)\}\s*\{([^{}]*)\}`)
	sqrtRe    = regexp.MustCompile(`\\sqrt\s*\{([^{}]*)\}`)
	cmdRe     = regexp.MustCompile(`\\([A-Za-z]+|[%&_#${},;:! ])`)
	quotesRe  = regexp.MustCompile("``([^`']*)''")
	spaceRe   = regexp.MustCompile(`\s+`)
)

// Clean converts LaTeX markup to plain text and collapses whitespace.
// Text without backslashes or dollars is only whitespace-collapsed.
func Clean(s string) string {
	if strings.ContainsAny(s, `\$`) || strings.Contains(s, "``") {
		s = clean(s)
	}
	return strings.TrimSpace(spaceRe.ReplaceAllString(s, " "))
}

func clean(s string) string {
	s = quotesRe.ReplaceAllString(s, "“$1”")
	const dollar = "\x00" // escaped \$ survives the math-delimiter removal
	s = strings.ReplaceAll(s, `\$`, dollar)
	for range 3 { // nested wrappers: \mathbf{\hat{x}}
		prev := s
		s = wrapperRe.ReplaceAllString(s, "$1")
		s = fracRe.ReplaceAllString(s, "$1/$2")
		s = sqrtRe.ReplaceAllString(s, "√($1)")
		if s == prev {
			break
		}
	}
	// Math segments: drop grouping braces, then the delimiters.
	var b strings.Builder
	inMath := false
	for _, part := range strings.SplitAfter(s, "$") {
		seg, isDelim := strings.CutSuffix(part, "$")
		if inMath {
			seg = strings.NewReplacer(`\{`, "\x01", `\}`, "\x02").Replace(seg)
			seg = strings.NewReplacer("{", "", "}", "").Replace(seg)
			seg = strings.NewReplacer("\x01", "{", "\x02", "}").Replace(seg)
		}
		b.WriteString(seg)
		if isDelim {
			inMath = !inMath
		}
	}
	s = b.String()
	s = cmdRe.ReplaceAllStringFunc(s, func(m string) string {
		name := m[1:]
		if r, ok := symbols[name]; ok {
			return r
		}
		return name // unknown command: keep its name, drop the backslash
	})
	return strings.ReplaceAll(s, dollar, "$")
}
