package negotiation

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAccept(t *testing.T) {
	assert.Equal(t, "b", SelectQValue("a; q=0.5, b;q=1.0,c; q=0.3", []string{"a", "b", "d"}))
}

func TestAcceptBest(t *testing.T) {
	assert.Equal(t, "b", SelectQValue("a; q=1.0, b;q=1.0,c; q=0.3", []string{"b", "a"}))
}

func TestAcceptSimple(t *testing.T) {
	assert.Equal(t, "b", SelectQValue("a; q=0.5, b,c; q=0.3", []string{"a", "b", "c"}))
}

func TestAcceptSingle(t *testing.T) {
	assert.Equal(t, "b", SelectQValue("b", []string{"a", "b", "c"}))
}

func TestNoMatch(t *testing.T) {
	assert.Empty(t, SelectQValue("a; q=1.0, b;q=1.0,c; q=0.3", []string{"d", "e"}))
}

func TestAcceptFast(t *testing.T) {
	assert.Equal(t, "b", SelectQValueFast("a; q=0.5, b;q=1.0,c; q=0.3", []string{"a", "b", "d"}))
}

func TestAcceptFast2(t *testing.T) {
	assert.Equal(t, "application/cbor", SelectQValueFast("application/ion;q=0.6,application/json;q=0.5,application/yaml;q=0.5,text/*;q=0.2,application/cbor;q=0.9,application/msgpack;q=0.8,*/*", []string{"application/json", "application/cbor"}))
}

func TestAcceptFast3(t *testing.T) {
	assert.Equal(t, "text/html", SelectQValueFast("text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.7", []string{"text/html", "application/json", "application/cbor"}))
}

func TestAcceptFast4(t *testing.T) {
	assert.Equal(t, "application/yaml", SelectQValueFast("application/yaml", []string{"application/json", "application/yaml", "application/cbor"}))
}

func TestAcceptBestFast(t *testing.T) {
	assert.Equal(t, "b", SelectQValueFast("a; q=1.0, b;q=1.0,c; q=0.3", []string{"b", "a"}))
}

func TestNoMatchFast(t *testing.T) {
	assert.Empty(t, SelectQValueFast("a; q=1.0, b;q=1.0,c; q=0.3", []string{"d", "e"}))
}

func TestMalformedFast(t *testing.T) {
	assert.Empty(t, SelectQValueFast("a;,", []string{"d", "e"}))
	assert.Equal(t, "a", SelectQValueFast(",a ", []string{"a", "b"}))
	assert.Empty(t, SelectQValueFast("a;;", []string{"a", "b"}))
	assert.Empty(t, SelectQValueFast(";,", []string{"a", "b"}))
	assert.Equal(t, "a", SelectQValueFast("a;q=invalid", []string{"a", "b"}))
	assert.Equal(t, "b", SelectQValueFast("a;,b", []string{"b"}))
	assert.Equal(t, "b", SelectQValueFast("a; ,b", []string{"b"}))
	assert.Empty(t, SelectQValueFast("a;,b", []string{"application/json"}))
}

func TestQValues(t *testing.T) {
	allowed := []string{"application/json", "application/cbor"}

	for _, tc := range []struct {
		name     string
		header   string
		expected string
	}{
		{"last weight is used", "application/cbor;q=0.9, application/json;q=0.5", "application/cbor"},
		{"last weight with trailing space", "application/cbor;q=0.9, application/json;q=0.5 ", "application/cbor"},
		{"zero is not acceptable", "application/json;q=0, application/cbor;q=0.1", "application/cbor"},
		{"zero with decimals", "application/cbor;q=0.1, application/json;q=0.000", "application/cbor"},
		{"only zero", "application/json;q=0", ""},
		{"weight after another parameter", "application/json;charset=utf-8;q=0.1, application/cbor;q=0.5", "application/cbor"},
		{"parameter after the weight", "application/json;q=0.1;ext=1, application/cbor;q=0.5", "application/cbor"},
		{"parameter without a weight", "application/json;q=0.5, application/cbor;v=1", "application/cbor"},
		{"uppercase weight", "application/json;Q=0.1, application/cbor;Q=0.5", "application/cbor"},
		{"invalid weight is ignored", "application/json;q=0.5, application/cbor;q=x", "application/cbor"},
		{"tie prefers the first allowed", "application/cbor;q=0.5, application/json;q=0.5", "application/json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expected, SelectQValue(tc.header, allowed))
			assert.Equal(t, tc.expected, SelectQValueFast(tc.header, allowed))
		})
	}
}

var BenchResult string

func BenchmarkMatch(b *testing.B) {
	header := "application/ion;q=0.6,application/json;q=0.5,application/yaml;q=0.5,text/*;q=0.2,application/cbor;q=0.9,application/msgpack;q=0.8,*/*"
	allowed := []string{"application/json", "application/yaml", "application/cbor"}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		BenchResult = SelectQValue(header, allowed)
	}
}

func BenchmarkMatchFast(b *testing.B) {
	header := "application/ion;q=0.6,application/json;q=0.5,application/yaml;q=0.5,text/*;q=0.2,application/cbor;q=0.9,application/msgpack;q=0.8,*/*"
	allowed := []string{"application/json", "application/yaml", "application/cbor"}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		BenchResult = SelectQValueFast(header, allowed)
	}
}
