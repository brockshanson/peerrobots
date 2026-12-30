//go:build !standins

// Package standins says whether this build of peer runs test programs in place
// of the vendors, which cannot pass the check that each real one gets.
package standins

const Only = false
