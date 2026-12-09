package npk

import "testing"

func TestVersionRoundTrip(test *testing.T) {
	for _, text := range []string{"7.1", "7.1.5", "7.1beta1", "7.1rc5", "7.20beta2", "7.26beta8", "7.14.3"} {
		version, err := ParseVersion(text)
		if err != nil {
			test.Fatal(err)
		}
		if version.String() != text {
			test.Errorf("%s: printed as %s", text, version)
		}
	}
	for _, text := range []string{"7", "7.1.2.3", "7.1.2rc1", "7.xbeta1", "7.1rc"} {
		if _, err := ParseVersion(text); err == nil {
			test.Errorf("%s: parsed", text)
		}
	}
}

func TestVersionOrder(test *testing.T) {
	order := []string{"7.1beta1", "7.1beta6", "7.1rc1", "7.1rc5", "7.1", "7.1.1", "7.1.5", "7.2beta1", "7.14.3", "7.15beta9", "7.20beta2"}
	for index := 1; index < len(order); index++ {
		earlier, _ := ParseVersion(order[index-1])
		later, _ := ParseVersion(order[index])
		if !earlier.Less(later) || later.Less(earlier) {
			test.Errorf("want %s < %s", earlier, later)
		}
	}
}
