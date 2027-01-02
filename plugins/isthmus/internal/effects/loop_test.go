package effects

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The client repeats a sound forever at LoopCount -1, whatever gophertunnel's comment says. 0 plays it once.
func TestSoundsPlayOnce(t *testing.T) {
	for _, dir := range []string{".", "../session", "../entity"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatal(dir, err)
		}
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix(f, "_test.go") && strings.Contains(string(b), "LoopCount:") {
				t.Errorf("%s sets LoopCount", f)
			}
		}
	}
}
