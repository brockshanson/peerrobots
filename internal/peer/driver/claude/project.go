package claude

import (
	"path/filepath"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

// anyBut matches one character other than c in either case. Claude does not
// read "[!c]" as the opposite of "[c]".
func anyBut(c byte) string {
	out, last := "[", rune(0)
	for r := ' '; r <= 127; r++ {
		if r == 127 || strings.ContainsRune(`/[]\^`+strings.ToLower(string(c))+strings.ToUpper(string(c)), r) {
			if last != 0 {
				out += string(last) + "-" + string(r-1)
			}
			last = 0
		} else if last == 0 {
			last = r
		}
	}
	return out + "\u0080-\uffff]"
}

func closedAround(hide []string, own string) ([]string, error) {
	own, err := seatfile.RealPath(own)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, path := range hide {
		inside, err := filepath.Rel(path, own)
		if err != nil || inside == "." || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
			out = append(out, path)
			continue
		}
		for _, name := range strings.Split(inside, string(filepath.Separator)) {
			for i := range len(name) {
				out = append(out, path+"/"+name[:i]+anyBut(name[i])+"*")
				if i > 0 {
					out = append(out, path+"/"+name[:i])
				}
			}
			out = append(out, path+"/"+name+"?*")
			path = filepath.Join(path, name)
		}
	}
	return out, nil
}
