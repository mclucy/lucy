package style

import "testing"

func TestImageSourcesSafe(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		text string
		want bool
	}{
		{name: "no images", text: "plain description", want: true},
		{name: "link only", text: "[docs](/dev/stdin)", want: true},
		{name: "embedded image", text: "![badge](data:image/png;base64,AAAA)", want: true},
		{name: "local path", text: "![preview](/dev/stdin)", want: false},
		{name: "relative path", text: "![preview](images/preview.png)", want: false},
		{name: "remote url", text: "![preview](https://example.com/preview.png)", want: true},
		{name: "protocol-relative url", text: "![preview](//host/share/preview.png)", want: false},
		{name: "file url", text: "![preview](file:///dev/stdin)", want: false},
		{name: "reference image", text: "![preview][shot]\n\n[shot]: /dev/stdin", want: false},
		{name: "html image", text: `<img src="/dev/stdin">`, want: false},
		{name: "embedded html image", text: `<img src="data:image/png;base64,AAAA">`, want: true},
		{name: "code sample", text: "```\n![preview](/dev/stdin)\n```", want: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := ImageSourcesSafe(test.text); got != test.want {
				t.Fatalf("ImageSourcesSafe(%q) = %v, want %v", test.text, got, test.want)
			}
		})
	}
}
