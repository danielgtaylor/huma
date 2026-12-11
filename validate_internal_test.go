package huma

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFoldMatch(t *testing.T) {
	for _, tc := range []struct {
		key, name string
		want      bool
	}{
		{"name", "name", true},
		{"NAME", "name", true},
		{"n_a-me", "name", true},
		{"-na_me_", "n-a-m-e", true},
		{"_", "", true},
		{"K", "k", true}, // Kelvin sign
		{"ſ", "S", true}, // long s
		{"nam", "name", false},
		{"names", "name", false},
		{"n.ame", "name", false},
	} {
		assert.Equal(t, tc.want, foldMatch(tc.key, tc.name), "%q %q", tc.key, tc.name)
	}
}
