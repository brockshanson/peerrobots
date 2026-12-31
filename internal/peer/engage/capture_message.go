package engage

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

const captureTitleRunes = 72

func captureMessage(registryRoot string, row *registry.Row) string {
	title := taskTitle(hireTask(registryRoot, row))
	if title == "" {
		return fmt.Sprintf("chore(hire): capture lane work (%s)", row.EngagementID)
	}
	return fmt.Sprintf("%s\n\nPeer-Hire: %s %s\n", title, row.Seat, row.EngagementID)
}

// hireTask finds the caller's own words. Only a family's parent row keeps them
// alone; an attempt's brief has peer's instructions and the role in front.
func hireTask(registryRoot string, row *registry.Row) string {
	if row.ParentEngagementID != nil {
		if parent, err := registry.Load(registryRoot, *row.ParentEngagementID); err == nil {
			data, _ := parent.Brief.Read()
			return string(data)
		}
	}
	data, _ := row.Brief.Read()
	for _, intro := range []string{localHireBrief, ledgerBrokerBrief} {
		_, task, found := strings.Cut(string(data), intro)
		if found && row.Role != nil {
			_, task, found = strings.Cut(task, "\n\n---\n\n")
		}
		if found {
			return task
		}
	}
	return ""
}

func taskTitle(task string) string {
	for _, line := range strings.Split(task, "\n") {
		line = strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				return ' '
			}
			if !unicode.IsPrint(r) {
				return -1
			}
			return r
		}, strings.ToValidUTF8(line, ""))
		line = strings.Join(strings.Fields(strings.TrimLeft(strings.TrimSpace(line), "#")), " ")
		if line == "" {
			continue
		}
		runes := []rune(line)
		if len(runes) <= captureTitleRunes {
			return line
		}
		short := string(runes[:captureTitleRunes-3])
		if at := strings.LastIndexByte(short, ' '); at > captureTitleRunes/2 {
			short = short[:at]
		}
		return strings.TrimRight(short, " ,;:.") + "..."
	}
	return ""
}
