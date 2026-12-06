package npk

import "testing"

func TestVersionRoundTrip(t *testing.T) {
	for _, s := range []string{"7.1", "7.1.5", "7.1beta1", "7.1rc5", "7.20beta2", "7.26beta8", "7.14.3"} {
		v, err := ParseVersion(s)
		if err != nil {
			t.Fatal(err)
		}
		if v.String() != s {
			t.Errorf("%s: printed as %s", s, v)
		}
	}
	for _, s := range []string{"7", "7.1.2.3", "7.1.2rc1", "7.xbeta1", "7.1rc"} {
		if _, err := ParseVersion(s); err == nil {
			t.Errorf("%s: parsed", s)
		}
	}
}

func TestVersionOrder(t *testing.T) {
	order := []string{"7.1beta1", "7.1beta6", "7.1rc1", "7.1rc5", "7.1", "7.1.1", "7.1.5", "7.2beta1", "7.14.3", "7.15beta9", "7.20beta2"}
	for i := 1; i < len(order); i++ {
		a, _ := ParseVersion(order[i-1])
		b, _ := ParseVersion(order[i])
		if !a.Less(b) || b.Less(a) {
			t.Errorf("want %s < %s", a, b)
		}
	}
}
