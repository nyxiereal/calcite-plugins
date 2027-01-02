package session

import "testing"

func TestSqueeze(t *testing.T) {
	for in, want := range map[string]string{
		"/tpa .Host ":                "/tpa .Host",
		"/tpa  .Host":                "/tpa .Host",
		"/ home  base  ":             "/home base",
		"/home":                      "/home",
		`/give @s a{n:"two  sp "}  `: `/give @s a{n:"two  sp "}`,
		`/say "a \"  b"  c`:          `/say "a \"  b" c`,
		"/msg Bob it's  fine ":       "/msg Bob it's fine",
	} {
		if got := squeeze(in); got != want {
			t.Errorf("%q became %q, want %q", in, got, want)
		}
	}
}
