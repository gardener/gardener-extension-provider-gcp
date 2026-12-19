package client

import (
	"reflect"
)

// isEquivalent returns whether two slices contain the same elements with the same multiplicities, regardless of order.
// Elements are compared using reflect.DeepEqual.
func isEquivalent[T any](s1, s2 []T) bool {
	if len(s1) != len(s2) {
		return false
	}
	matched := make([]bool, len(s2))
outer:
	for _, v := range s1 {
		for i, e := range s2 {
			if !matched[i] && reflect.DeepEqual(v, e) {
				matched[i] = true
				continue outer
			}
		}
		return false
	}
	return true
}
