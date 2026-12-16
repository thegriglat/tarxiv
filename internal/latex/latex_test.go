package latex

import "testing"

func TestClean(t *testing.T) {
	tests := []struct{ in, want string }{
		{"plain  text\n here", "plain text here"},
		{`up to $3\times$ faster`, "up to 3× faster"},
		{`a $\sim$40\% gain`, "a ~40% gain"},
		{`$O(n^{2})$ time and $\mathcal{O}(\log n)$ memory`, "O(n^2) time and O(log n) memory"},
		{`\textbf{Bold} and \emph{em}`, "Bold and em"},
		{`$\alpha \leq 0.5$, $\epsilon$-DP`, "α ≤ 0.5, ε-DP"},
		{`costs \$5 per run`, "costs $5 per run"},
		{`ratio $\frac{a}{b}$`, "ratio a/b"},
		{"``quoted''", "“quoted”"},
		{`$\{x_i\}$`, "{x_i}"},
		{`unknown \foo macro`, "unknown foo macro"},
		{`$1.5\,\mathrm{ms}$`, "1.5 ms"},
	}
	for _, tt := range tests {
		if got := Clean(tt.in); got != tt.want {
			t.Errorf("Clean(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
