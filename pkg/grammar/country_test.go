package grammar

import (
	"fmt"
	"testing"
)

func TestPickCountry(t *testing.T) {
	parse := func(username string) Spec {
		t.Helper()
		s, err := Parse(username)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := parse("country-US_de-type-business"); s.String() != "country-us_de-type-business" {
		t.Errorf("String() = %q", s)
	}
	for _, username := range []string{"", "country-us", "country-us-sid-a"} {
		if s := parse(username); s.PickCountry() != s {
			t.Errorf("PickCountry changed %q", username)
		}
	}

	random := map[string]int{}
	bySID := map[string]int{}
	for i := range 300 {
		random[parse("country-us_de_jp").PickCountry().Country]++
		sid := fmt.Sprintf("-sid-s%d", i)
		picked := parse("country-us_de_jp" + sid).PickCountry().Country
		bySID[picked]++
		if again := parse("country-jp_us_de" + sid).PickCountry().Country; again != picked {
			t.Errorf("%s: the order of the list changed %s to %s", sid, picked, again)
		}
		if shorter := parse("country-us_de" + sid).PickCountry().Country; picked != "jp" && shorter != picked {
			t.Errorf("%s: removing jp moved a session from %s to %s", sid, picked, shorter)
		}
	}
	for _, counts := range []map[string]int{random, bySID} {
		for _, country := range []string{"us", "de", "jp"} {
			if counts[country] < 60 {
				t.Errorf("uneven picks: %v", counts)
			}
		}
	}
}
