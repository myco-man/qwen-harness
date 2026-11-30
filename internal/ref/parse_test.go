package ref

import "testing"

func TestParse(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []Ref
	}{
		{
			name: "bare path",
			in:   "explain @src/foo.go",
			want: []Ref{{Path: "src/foo.go"}},
		},
		{
			name: "at start of string",
			in:   "@src/foo.go is what",
			want: []Ref{{Path: "src/foo.go"}},
		},
		{
			name: "line range",
			in:   "what does @src/foo.go:40-90 do",
			want: []Ref{{Path: "src/foo.go", Start: 40, End: 90}},
		},
		{
			name: "single line",
			in:   "@src/foo.go:40",
			want: []Ref{{Path: "src/foo.go", Start: 40, End: 40}},
		},
		{
			name: "open ended range to EOF",
			in:   "@src/foo.go:40-",
			want: []Ref{{Path: "src/foo.go", Start: 40, End: 0}},
		},
		{
			name: "trailing question mark is not part of the path",
			in:   "what is @src/foo.go?",
			want: []Ref{{Path: "src/foo.go"}},
		},
		{
			name: "trailing punctuation after a range",
			in:   "see @src/foo.go:1-10.",
			want: []Ref{{Path: "src/foo.go", Start: 1, End: 10}},
		},
		{
			name: "comma separated list",
			in:   "compare @a.go, @b.go",
			want: []Ref{{Path: "a.go"}, {Path: "b.go"}},
		},
		{
			name: "parenthesised",
			in:   "the helper (@src/foo.go) is used",
			want: []Ref{{Path: "src/foo.go"}},
		},
		{
			name: "quoted path with spaces",
			in:   `read @"my notes.md" please`,
			want: []Ref{{Path: "my notes.md"}},
		},
		{
			name: "absolute path",
			in:   "@/etc/hosts",
			want: []Ref{{Path: "/etc/hosts"}},
		},
		{
			name: "home relative",
			in:   "@~/.bashrc",
			want: []Ref{{Path: "~/.bashrc"}},
		},
		{
			name: "multiple refs same line",
			in:   "@a.go:1-5 and @b.go:7",
			want: []Ref{{Path: "a.go", Start: 1, End: 5}, {Path: "b.go", Start: 7, End: 7}},
		},

		// Negative cases: things that look like refs but are not.
		{
			name: "email address is not a ref",
			in:   "mail kolendo.software@gmail.com about it",
			want: nil,
		},
		{
			name: "bare at sign",
			in:   "cost @ 5 dollars",
			want: nil,
		},
		{
			name: "no refs at all",
			in:   "just a question",
			want: nil,
		},
		{
			name: "go struct tag is not a ref",
			in:   "the field has json:\"name\" on it",
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Parse(tt.in)
			if len(got) != len(tt.want) {
				t.Fatalf("got %d refs %+v, want %d %+v", len(got), got, len(tt.want), tt.want)
			}
			for i := range tt.want {
				if got[i].Path != tt.want[i].Path {
					t.Errorf("ref %d path = %q, want %q", i, got[i].Path, tt.want[i].Path)
				}
				if got[i].Start != tt.want[i].Start || got[i].End != tt.want[i].End {
					t.Errorf("ref %d range = %d-%d, want %d-%d",
						i, got[i].Start, got[i].End, tt.want[i].Start, tt.want[i].End)
				}
			}
		})
	}
}

func TestSpan(t *testing.T) {
	tests := []struct {
		ref  Ref
		want string
	}{
		{Ref{}, ""},
		{Ref{Start: 40, End: 90}, ":40-90"},
		{Ref{Start: 40, End: 40}, ":40"},
		{Ref{Start: 40}, ":40-"},
	}
	for _, tt := range tests {
		if got := tt.ref.Span(); got != tt.want {
			t.Errorf("Span(%+v) = %q, want %q", tt.ref, got, tt.want)
		}
	}
}

func TestValidRejectsInvertedRange(t *testing.T) {
	if err := (Ref{Start: 90, End: 40}).Valid(); err == nil {
		t.Error("want error for inverted range, got nil")
	}
	if err := (Ref{Start: 40, End: 90}).Valid(); err != nil {
		t.Errorf("want nil for valid range, got %v", err)
	}
	if err := (Ref{Start: 40}).Valid(); err != nil {
		t.Errorf("want nil for open range, got %v", err)
	}
}
