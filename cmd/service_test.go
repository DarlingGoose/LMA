package cmd

import (
	"strings"
	"testing"
)

func TestConnectorUnit(t *testing.T) {
	unit, err := connectorUnit(`/opt/my apps/lma%1`, `work profile`, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`ExecStart="/opt/my apps/lma%%1" connect --capacity 2 --profile "work profile"`,
		"Restart=on-failure", "WantedBy=default.target",
	} {
		if !strings.Contains(unit, want) {
			t.Fatalf("unit missing %q: %s", want, unit)
		}
	}
	if strings.Contains(unit, "token") {
		t.Fatal("unit must not contain credentials")
	}
	for _, input := range []string{"", "bad\nprofile", "bad\rprofile", "bad\x00profile"} {
		if _, err := systemdQuote(input); err == nil {
			t.Fatalf("accepted unsafe argument %q", input)
		}
	}
	if _, err := connectorUnit("relative/lma", "", 1); err == nil {
		t.Fatal("accepted relative binary path")
	}
	for _, capacity := range []int{0, -1, 65} {
		if _, err := connectorUnit("/usr/bin/lma", "", capacity); err == nil {
			t.Fatalf("accepted invalid capacity %d", capacity)
		}
	}
}
