package main

import "testing"

func TestToASCII(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "plain", in: "Cat food", want: "Cat food"},
		{name: "accent", in: "café", want: "cafe"},
		{name: "german", in: "straße", want: "strasse"},
		{name: "ligature", in: "Æsop", want: "AEsop"},
		{name: "quotes and dash", in: "“hi” — it’s", want: `"hi" - it's`},
		{name: "ellipsis", in: "wait…", want: "wait..."},
		{name: "nbsp", in: "hello\u00A0world", want: "hello world"},
		{name: "emoji dropped", in: "hi\U0001F600there", want: "hithere"},
		{name: "escape dropped", in: "a\x1bb", want: "ab"},
		{name: "newline kept", in: "a\nb", want: "a\nb"},
		{name: "tab becomes space", in: "a\tb", want: "a b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := toASCII(tt.in); got != tt.want {
				t.Fatalf("toASCII(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
