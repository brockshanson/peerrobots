package bridge

import (
	"fmt"
	"reflect"
	"sort"
)

// EquivalentReceipts compares two receipts for the same logical engagement
// and returns the list of human-readable differences that break
// equivalence — empty means equivalent. Both receipts are expected to be
// individually Valid; call Validate first.
func EquivalentReceipts(a, b Receipt) []string {
	var diffs []string
	ta := reflect.TypeOf(a)
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)

	for i := 0; i < ta.NumField(); i++ {
		f := ta.Field(i)
		class := f.Tag.Get("equivalence")
		switch class {
		case "invariant":
			if f.Name == "Artifacts" {
				diffs = append(diffs, artifactSetDiffs(a.Artifacts, b.Artifacts)...)
				continue
			}
			if !reflect.DeepEqual(va.Field(i).Interface(), vb.Field(i).Interface()) {
				diffs = append(diffs, fmt.Sprintf("invariant field %s differs: %v != %v", f.Name, va.Field(i).Interface(), vb.Field(i).Interface()))
			}
		case "host-variant":
		case "host-authored":
			// Never load-bearing for equality, but it must have crossed the
			// boundary: a value that is neither verbatim-admissible nor the
			// Unadmitted constant was copied around the boundary, which is
			// the bypass the observable boundary exists to prevent.
			for _, r := range []struct {
				side string
				rec  Receipt
			}{{"a", a}, {"b", b}} {
				var rep Report
				admitted := AdmitReceipt(r.rec, &rep)
				if admitted.Host != r.rec.Host {
					diffs = append(diffs, fmt.Sprintf("host-authored field %s on receipt %s did not pass the admission boundary", f.Name, r.side))
				}
			}
		default:
			diffs = append(diffs, fmt.Sprintf("field %s has no equivalence class — classification is a decision, not a default", f.Name))
		}
	}
	return diffs
}

func artifactSetDiffs(a, b []Artifact) []string {
	var diffs []string
	index := func(list []Artifact) map[string]string {
		m := make(map[string]string, len(list))
		for _, art := range list {
			m[art.SHA256] = art.Kind
		}
		return m
	}
	ma, mb := index(a), index(b)
	keys := make([]string, 0, len(ma)+len(mb))
	for k := range ma {
		keys = append(keys, k)
	}
	for k := range mb {
		if _, seen := ma[k]; !seen {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		ka, inA := ma[k]
		kb, inB := mb[k]
		switch {
		case !inA:
			diffs = append(diffs, fmt.Sprintf("artifact %s present only in receipt b", k))
		case !inB:
			diffs = append(diffs, fmt.Sprintf("artifact %s present only in receipt a", k))
		case ka != kb:
			diffs = append(diffs, fmt.Sprintf("artifact %s kind differs: %s != %s", k, ka, kb))
		}
	}
	return diffs
}
