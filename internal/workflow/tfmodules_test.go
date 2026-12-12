package workflow

import (
	"slices"
	"testing"
)

func TestModuleSourcesAreTheActiveModuleBlocks(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{"a block", "module \"waf\" {\n  source = \"../modules/waf\"\n  count  = 1\n}\n", []string{"../modules/waf"}},
		{"one line", `module "waf" { source = "../modules/waf" }`, []string{"../modules/waf"}},
		{"source after a nested block", "module \"waf\" {\n  providers = { aws = aws.east }\n  source = \"./waf\"\n}\n", []string{"./waf"}},
		{"a block comment", "/*\nmodule \"waf\" {\n  source = \"../modules/waf\"\n}\n*/\n", nil},
		{"line comments", "# module \"waf\" { source = \"../a\" }\n// module \"b\" { source = \"../b\" }\n", nil},
		{"commented-out source", "module \"waf\" {\n  # source = \"../old\"\n  source = \"../new\"\n}\n", []string{"../new"}},
		{"a heredoc", "locals {\n  doc = <<-EOT\n    module \"waf\" { source = \"../a\" }\n  EOT\n}\nmodule \"b\" { source = \"../b\" }\n", []string{"../b"}},
		{"a string", `locals { x = "module \"waf\" { source = \"../a\" }" }`, nil},
		{"source in a nested map", "module \"waf\" {\n  source = \"../waf\"\n  tags = { source = \"../not\" }\n}\n", []string{"../waf"}},
		{"source outside a module", "resource \"x\" \"y\" {\n  source = \"../not\"\n}\n", nil},
		{"an interpolation before it", "locals { a = \"${var.x}}\" }\nmodule \"m\" { source = \"../m\" }\n", []string{"../m"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := moduleSources(tt.src); !slices.Equal(got, tt.want) {
				t.Errorf("sources = %q, want %q", got, tt.want)
			}
		})
	}
}
