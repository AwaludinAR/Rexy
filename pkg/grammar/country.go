package grammar

import (
	"crypto/sha256"
	"math/rand/v2"
	"slices"
	"strings"
)

const countrySeparator = "_"

func isCountryList(s string) bool {
	return !slices.ContainsFunc(strings.Split(s, countrySeparator), func(c string) bool {
		return len(c) != 2 || !isLowerAlpha(c)
	})
}

func (s Spec) hasCountryList() bool {
	return strings.Contains(s.Country, countrySeparator)
}

// PickCountry replaces a list of countries with one of them. The pick depends
// on the SID, so a session keeps its country, and is random without one.
func (s Spec) PickCountry() Spec {
	if !s.hasCountryList() {
		return s
	}
	countries := strings.Split(s.Country, countrySeparator)
	if s.SID == "" {
		s.Country = countries[rand.N(len(countries))]
		return s
	}
	// Rendezvous hashing: changing the list moves only the sessions it has to.
	score := func(country string) string {
		sum := sha256.Sum256([]byte(country + " " + s.SID))
		return string(sum[:])
	}
	s.Country = slices.MaxFunc(countries, func(a, b string) int {
		return strings.Compare(score(a), score(b))
	})
	return s
}
