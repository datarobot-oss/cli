// Copyright 2026 DataRobot, Inc. and its affiliates.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package sanitize

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

// terminalPayload clears the screen, sets the window title through an OSC and
// rings the bell, between two words that must survive.
const terminalPayload = "keep\x1b[2J\x1b[31m\x1b]0;pwn\x07 this"

func TestClean_RemovesWhatReachesATerminalOrReadsAsAnInstruction(t *testing.T) {
	cases := map[string]struct {
		in   string
		want string
	}{
		"an escape sequence":       {"evil \x1b[2J\x1b[31mPWNED\x1b]0;pwn\x07 name", "evil [2J[31mPWNED]0;pwn name"},
		"a C1 control":             {"a\u009bmb", "amb"},
		"a bidi override":          {"gnp\u202e.exe", "gnp.exe"},
		"a zero width space":       {"a\u200bb", "ab"},
		"a Unicode tag character":  {"ok\U000E0041\U000E0042", "ok"},
		"a private use character":  {"ab", "ab"},
		"a line separator":         {"a b", "a b"},
		"a paragraph separator":    {"a b", "a b"},
		"invalid UTF-8":            {"a\xffb\xc3", "ab"},
		"a newline":                {"line one\nline two", "line one line two"},
		"a run of blanks":          {"  a \t\r\n b  ", "a b"},
		"plain text":               {"[DataRobot] Python 3.12 Applications Base", "[DataRobot] Python 3.12 Applications Base"},
		"text in another language": {"環境 ünï", "環境 ünï"},
		"nothing":                  {"", ""},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, c.want, Clean(c.in))
		})
	}
}

func TestClean_CutsALongStringAtTheLimit(t *testing.T) {
	got := Clean(strings.Repeat("é", textLimit+50))

	assert.Equal(t, textLimit, utf8.RuneCountInString(got))
}

func TestClean_KeepsAStringAtTheLimit(t *testing.T) {
	in := strings.Repeat("a", textLimit)

	assert.Equal(t, in, Clean(in))
}

func TestCleanAll_CleansEachItem(t *testing.T) {
	assert.Equal(t, []string{"a b", "ok"}, CleanAll([]string{"a\nb", "ok\u200b"}))
}

func TestCleanAll_ReturnsAnEmptyListForNil(t *testing.T) {
	assert.Equal(t, []string{}, CleanAll(nil))
}

// unsafeRune reports a rune that must not reach a report string.
func unsafeRune(r rune) bool {
	return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co, unicode.Cs, unicode.Zl, unicode.Zp)
}

func FuzzClean(f *testing.F) {
	for _, seed := range []string{"", "plain", terminalPayload, "a\u2028b", "gnp\u202e.exe", "ok\U000E0041", "a\xffb", "\ufffd", "\x9b2J", "\x1b]8;;http://evil\x07link\x1b]8;;\x07"} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, in string) {
		out := Clean(in)

		assert.True(t, utf8.ValidString(out), "the result is valid UTF-8")
		assert.False(t, strings.ContainsFunc(out, unsafeRune), "the result keeps an unsafe character: %q", out)
		assert.LessOrEqual(t, utf8.RuneCountInString(out), textLimit)
		assert.Equal(t, out, Clean(out), "cleaning twice changes nothing")
	})
}
