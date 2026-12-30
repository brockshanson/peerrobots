package script

import (
	"hash/crc64"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Script struct {
	Text  string
	End   string
	Delay time.Duration
	Junk  bool
	Loud  bool
}

func (s Script) Answers() bool { return s.End == "" && strings.TrimSpace(s.Text) != "" }

var marker = regexp.MustCompile(`SCRIPT-(\d+)\b`)

func Find(brief, seat string) (Script, bool) {
	all := marker.FindAllStringSubmatch(brief, -1)
	if all == nil {
		return Script{}, false
	}
	seed, err := strconv.ParseUint(all[len(all)-1][1], 10, 64)
	return New(seed, seat), err == nil
}

var texts = []string{
	"yes", "- one\n- two", "--- \nfinal", "{\"status\":\"error\"}", "line one\r\nline two", "caf\u00e9 \u2603 \U0001f600 \u202eabc", "\x1b[31mred\x1b[0m \a",
	"```json\n{\"a\": [1, 2]}\n```\n", "<tool_result>ok</tool_result>", "error: exit status 1", "\n\n  indented\n\n", "null", "a\tb\u0000c", "peer nudge x -- y", "",
}

func New(seed uint64, seat string) Script {
	r := rand.New(rand.NewPCG(seed, crc64.Checksum([]byte(seat), crc64.MakeTable(crc64.ISO))))
	s := Script{Text: texts[r.IntN(len(texts))]}
	if r.IntN(4) == 0 {
		s.Text = strings.Repeat("a long answer, line after line\n", 1+r.IntN(20000))
	}
	if r.IntN(6) == 0 {
		s.Text = strings.Repeat("one line that never ends ", 1+r.IntN(20000))
	}
	if s.Text != "" {
		s.Text += " #" + strconv.FormatUint(seed, 10)
	}
	if r.IntN(3) == 0 {
		s.End = []string{"exit", "kill", "cut", "silent", "exit-after"}[r.IntN(5)]
	}
	s.Delay = time.Duration(r.IntN(400)) * time.Millisecond
	s.Junk, s.Loud = r.IntN(4) == 0, r.IntN(4) == 0
	return s
}
