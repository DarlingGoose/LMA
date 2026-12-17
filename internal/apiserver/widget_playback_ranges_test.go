package apiserver

import "testing"

func TestPlaybackBoundedRanges(t *testing.T) {
	cases := []struct {
		input string
		want  string
		valid bool
	}{
		{"", "", true},
		{"bytes=0-", "bytes=0-8388607", true},
		{"bytes=100-200", "bytes=100-200", true},
		{"bytes=0-99999999", "bytes=0-8388607", true},
		{"bytes=-100", "bytes=-100", true},
		{"bytes=-99999999", "bytes=-8388608", true},
		{"bytes=200-100", "", false},
		{"bytes=0-1,4-5", "", false},
		{"bytes=-0", "", false},
		{"bytes=-", "", false},
		{"bytes=999999999999999999999-", "", false},
		{"bytes=0-\r\n", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			got, err := boundedPlaybackRange(tc.input)

			if (err == nil) != tc.valid ||
				got != tc.want {
				t.Fatalf(
					"got %q, %v; want %q",
					got, err, tc.want,
				)
			}
		})
	}
}

func TestPlaybackContentRanges(t *testing.T) {
	cases := []struct {
		request  string
		response string
		valid    bool
	}{
		{"bytes=0-99", "bytes 0-99/1000", true},
		{"bytes=0-99", "bytes 0-49/50", true},
		{"bytes=0-99", "bytes 10-99/1000", false},
		{"bytes=0-99", "bytes 0-100/1000", false},
		{"bytes=-100", "bytes 900-999/1000", true},
		{"bytes=-100", "bytes 0-49/50", true},
		{"bytes=-100", "bytes 0-99/1000", false},
		{"bytes=0-99", "bytes 0-99/*", false},
		{"bytes=0-99", "bytes 0-99/99", false},
	}

	for _, tc := range cases {
		t.Run(tc.response, func(t *testing.T) {
			actual, err := parsePlaybackContentRange(
				tc.response,
			)

			valid := err == nil &&
				playbackRangeMatches(tc.request, actual)

			if valid != tc.valid {
				t.Fatal("unexpected range validation")
			}
		})
	}
}
