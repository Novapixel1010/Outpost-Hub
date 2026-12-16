package config

import "testing"

func TestEffectiveLoop(t *testing.T) {
	for _, c := range []struct {
		card  CardRive
		theme string
		want  string
	}{
		{CardRive{}, RiveLoopAlways, ""},                                                   // no asset
		{CardRive{Asset: "a.riv"}, "", RiveLoopVisible},                                    // default
		{CardRive{Asset: "a.riv"}, "bogus", RiveLoopVisible},                               // bad theme value
		{CardRive{Asset: "a.riv"}, RiveLoopHover, RiveLoopHover},                           // inherit
		{CardRive{Asset: "a.riv"}, RiveLoopDisabled, ""},                                   // theme off
		{CardRive{Asset: "a.riv", Loop: RiveLoopAlways}, RiveLoopDisabled, RiveLoopAlways}, // card forces
		{CardRive{Asset: "a.riv", Loop: RiveLoopFocus}, RiveLoopVisible, RiveLoopFocus},
		{CardRive{Asset: "a.riv", Loop: RiveLoopAlways, Disabled: true}, RiveLoopAlways, ""}, // card off
	} {
		if got := c.card.EffectiveLoop(c.theme); got != c.want {
			t.Errorf("%+v with theme %q: %q, want %q", c.card, c.theme, got, c.want)
		}
	}
}

func TestServiceRiveLegacyTrigger(t *testing.T) {
	for trig, want := range map[string]string{"": "", "hover": "", "focus": "focus", "always": "always"} {
		if got := (Service{RiveAsset: "a.riv", RiveTrigger: trig}).Rive().Loop; got != want {
			t.Errorf("trigger %q: %q, want %q", trig, got, want)
		}
	}
	if got := (Service{RiveAsset: "a.riv", RiveTrigger: "always", RiveLoop: "hover"}).Rive().Loop; got != "hover" {
		t.Errorf("rive_loop must win: %q", got)
	}
	var s Service
	s.RiveTrigger = "always"
	s.SetRive(CardRive{Asset: "a.riv"})
	if s.RiveTrigger != "" || s.Rive().Loop != "" {
		t.Errorf("SetRive kept the old trigger: %+v", s)
	}
}

func TestRiveValidation(t *testing.T) {
	for _, ok := range []string{"", "card", "State Machine 1", "my_machine-2"} {
		if got, err := CleanRiveState("  " + ok + " "); err != nil || got != ok {
			t.Errorf("%q: %q %v", ok, got, err)
		}
	}
	for _, bad := range []string{"../x", "a/b", "<script>", "x\ny", string(make([]byte, 65))} {
		if _, err := CleanRiveState(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	c := Default()
	c.RiveLoop = "sometimes"
	if c.Validate() == nil {
		t.Error("bad theme loop accepted")
	}
	c = Default()
	c.Services["x.lan"] = Service{RiveAsset: "a.riv", RiveLoop: "disabled"}
	if c.Validate() == nil {
		t.Error("theme-only loop accepted on a card")
	}
	c = Default()
	c.CustomCards = map[string]CustomCard{"blog": {Title: "Blog", URL: "https://b.example", RiveAsset: "../a.riv"}}
	if c.Validate() == nil {
		t.Error("bad custom card asset accepted")
	}
}
