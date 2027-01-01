package tickets

import (
	"reflect"
	"testing"
)

// Ticket « Sécu relecture-diff-masque-par-gitattributes ».
func TestIsGitAttributesPath(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{".gitattributes", true},
		{"internal/deploy/.gitattributes", true},
		{"a/b/c/.gitattributes", true},
		{"gitattributes", false},
		{"x.gitattributes", false},
		{".gitattributes.md", false},
		{"docs/.gitattributes/x", false},
		{"", false},
	}
	for _, c := range cases {
		if got := IsGitAttributesPath(c.path); got != c.want {
			t.Errorf("IsGitAttributesPath(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

func TestGitAttributesPaths(t *testing.T) {
	got := GitAttributesPaths([]string{"a.go", ".gitattributes", "sub/.gitattributes", ".gitattributes"})
	if want := []string{".gitattributes", "sub/.gitattributes"}; !reflect.DeepEqual(got, want) {
		t.Errorf("GitAttributesPaths = %v, want %v", got, want)
	}
	if got := GitAttributesPaths([]string{"a.go"}); got != nil {
		t.Errorf("GitAttributesPaths(none) = %v, want nil", got)
	}
}

func TestIsSensitivePath_Gitattributes(t *testing.T) {
	if !IsSensitivePath("sub/.gitattributes") {
		t.Error("sub/.gitattributes is not sensitive")
	}
}
