package pr

import "testing"

func TestMarkdown(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{name: "plain text is kept", in: "Can this reuse the cursor?", want: "Can this reuse the cursor?"},
		{
			name: "details, summary and links",
			in: "<!-- linear-linkback -->\n<details>\n<summary><a href=\"https://linear.app/i/ENG-1\">ENG-1 Do it</a></summary>\n<p>\n\n" +
				"The ticket &amp; more.\n</p>\n</details>\n<!-- linear-review-link -->\n<p><a href=\"https://linear.app/r\">Review in Linear</a></p>\n",
			want: "**[ENG-1 Do it](https://linear.app/i/ENG-1)**\n\nThe ticket &amp; more.\n\n[Review in Linear](https://linear.app/r)",
		},
		{
			name: "a bold summary and inline tags",
			in:   "<details>\n<summary><strong>Codex Review Summary</strong>: ✅ Completed</summary>\n\nSee <code>x</code> at <relative-time datetime=\"t\">noon</relative-time><br/>next",
			want: "**Codex Review Summary**: ✅ Completed\n\nSee `x` at noon  \nnext",
		},
		{
			name: "code keeps its markup",
			in:   "Use `<details>` here:\n```html\n<!-- keep -->\n<details><summary>x</summary></details>\n```\n<sub>small</sub> Vec<T>",
			want: "Use `<details>` here:\n```html\n<!-- keep -->\n<details><summary>x</summary></details>\n```\nsmall Vec<T>",
		},
		{
			name: "a longer fence holds a shorter one, and code keeps its blank lines",
			in:   "````md\n```\n<details>keep</details>\n```\n\n\n\nstill code\n````\n<b>bold</b>",
			want: "````md\n```\n<details>keep</details>\n```\n\n\n\nstill code\n````\n**bold**",
		},
		{
			name: "escaped markup stays escaped, and a hard break is kept",
			in:   "Use &lt;details&gt; here  \nthen\n\n\n\nmore",
			want: "Use &lt;details&gt; here  \nthen\n\nmore",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Markdown(tt.in); got != tt.want {
				t.Errorf("Markdown =\n%q\nwant\n%q", got, tt.want)
			}
		})
	}
}
