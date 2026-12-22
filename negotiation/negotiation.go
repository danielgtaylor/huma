// Package negotiation provides utilities for working with HTTP client-
// driven content negotiation. It provides a zero-allocation utility for
// determining the best content type for the server to encode a response.
package negotiation

import (
	"slices"
	"strconv"
	"strings"
)

// parseQ returns the weight from a `q=0.5` parameter. The second return value
// is false if the parameter is not a valid weight.
func parseQ(param string) (float64, bool) {
	if len(param) < 2 || (param[0] != 'q' && param[0] != 'Q') || param[1] != '=' {
		return 0, false
	}
	q, err := strconv.ParseFloat(param[2:], 64)
	return q, err == nil
}

// SelectQValue selects and returns the best value from the allowed set
// given a header with optional quality values, as you would get for an
// Accept or Accept-Encoding header. The *first* item in allowed is preferred
// if there is a tie. Values with a weight of 0 are not acceptable to the client
// and are never selected. If nothing matches, returns an empty string.
func SelectQValue(header string, allowed []string) string {
	formats := strings.Split(header, ",")
	best := ""
	bestQ := 0.0
	for _, format := range formats {
		parts := strings.Split(format, ";")
		name := strings.Trim(parts[0], " \t")

		found := slices.Contains(allowed, name)

		if !found {
			// Skip formats we don't support.
			continue
		}

		// Default weight to 1 if no value is passed.
		q := 1.0
		for _, param := range parts[1:] {
			if parsed, ok := parseQ(strings.Trim(param, " \t")); ok {
				q = parsed
			}
		}

		if q <= 0 {
			// The client explicitly does not accept this format.
			continue
		}

		// Prefer the first one if there is a tie.
		if q > bestQ || (q == bestQ && name == allowed[0]) {
			bestQ = q
			best = name
		}
	}

	return best
}

// SelectQValueFast is a faster version of SelectQValue that does not
// need any dynamic memory allocations.
func SelectQValueFast(header string, allowed []string) string {
	best := ""
	bestQ := 0.0

	name := ""
	q := 1.0
	start := 0
	end := 0

	for pos, char := range header {
		// Format is like "a; q=0.5, b;q=1.0,c; q=0.3"
		if char == ';' {
			if name == "" {
				name = header[start : end+1]
			} else if parsed, ok := parseQ(header[start : end+1]); ok {
				// The weight can follow other parameters, e.g. "a;v=1;q=0.5".
				q = parsed
			}
			start = pos + 1
			end = start
			continue
		}

		if char == ',' || pos == len(header)-1 {
			if char != ',' && char != ' ' && char != '\t' {
				// Update the end if it's not a comma or whitespace (i.e. end of string).
				end = pos
			}
			if name == "" {
				// No name yet means we did not encounter a `;`. Either this is a `,`
				// or the end of the string so whatever we have is the name.
				// Example: "a, b, c"
				name = header[start : end+1]
			} else if parsed, ok := parseQ(header[start : end+1]); ok {
				q = parsed
			}
			start = pos + 1
			end = start

			found := slices.Contains(allowed, name)

			// Skip formats we don't support or the client explicitly does not accept.
			if found && q > 0 && (q > bestQ || (q == bestQ && name == allowed[0])) {
				bestQ = q
				best = name
			}
			name = ""
			q = 1.0
			continue
		}

		if char != ' ' && char != '\t' {
			// Only advance end if it's not whitespace.
			end = pos
			if header[start] == ' ' || header[start] == '\t' {
				// Trim leading whitespace.
				start = pos
			}
		}
	}

	return best
}
