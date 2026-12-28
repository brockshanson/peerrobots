package role

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/peerrobots/peerrobots/internal/peer/siteproxy"
)

const maxSites = 32

func parseSites(node *yaml.Node) (string, error) {
	var sites []string
	for _, item := range node.Content {
		site, err := scalar("net", item)
		if err != nil {
			return "", err
		}
		if !siteproxy.ValidHost(site) {
			return "", fmt.Errorf("net: %q is not a site; write its exact name in lower case, such as go.dev, with no https://, path, port or *", site)
		}
		if slices.Contains(sites, site) {
			return "", fmt.Errorf("net: %q is given twice", site)
		}
		sites = append(sites, site)
	}
	if len(sites) == 0 {
		return "", errors.New("net: the list is empty; use none")
	}
	if len(sites) > maxSites {
		return "", fmt.Errorf("net: %d sites; the most is %d", len(sites), maxSites)
	}
	return SitesWord(sites), nil
}

func SitesWord(sites []string) string {
	sites = slices.Clone(sites)
	slices.Sort(sites)
	return strings.Join(sites, ",")
}

func siteList(word string) []string {
	sites := strings.Split(word, ",")
	if slices.ContainsFunc(sites, func(s string) bool { return !siteproxy.ValidHost(s) }) {
		return nil
	}
	return sites
}

func (r *Role) Sites() []string {
	if r == nil {
		return nil
	}
	return siteList(r.Limits["net"])
}

func over(limit, word, most string) bool {
	if rank(limit, word) != rank(limit, most) || limit != "net" {
		return rank(limit, word) > rank(limit, most)
	}
	allowed := siteList(most)
	return slices.ContainsFunc(siteList(word), func(s string) bool { return !slices.Contains(allowed, s) })
}

func words(limit string) string {
	if sites := siteList(limit); len(sites) > 1 {
		return "[" + strings.Join(sites, ", ") + "]"
	}
	return limit
}

// Leaves warns where what a peer reads can go, or is empty for a role with no
// way out.
func (r *Role) Leaves() string {
	to := ""
	switch {
	case r.SearchesWeb():
		to = "the web"
	case len(r.Sites()) > 0:
		to = "the sites it names"
	default:
		return ""
	}
	return "This role can send anything it can read, including attachments, to " + to + "."
}
