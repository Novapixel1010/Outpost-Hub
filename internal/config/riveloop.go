package config

import (
	"fmt"
	"strings"
)

// Card animation playback ("loop") modes.
//
// The theme-level setting (Config.RiveLoop, or the theme's theme.json
// "rive_loop" when that's unset) applies to every animated card that
// doesn't choose its own (Service.RiveLoop / CustomCard.RiveLoop "").
// Whatever is chosen, the page never plays animations for visitors whose
// device asks for reduced motion, and only "always" keeps drawing while a
// card is scrolled out of view.
const (
	// RiveLoopVisible loops while the card is on screen and pauses it
	// when it scrolls away: the mobile-friendly default.
	RiveLoopVisible = "visible"
	// RiveLoopAlways loops all the time, on screen or not.
	RiveLoopAlways = "always"
	// RiveLoopHover plays while the card is pointed at or focused.
	RiveLoopHover = "hover"
	// RiveLoopFocus plays only while the card has keyboard focus
	// (per card only).
	RiveLoopFocus = "focus"
	// RiveLoopDisabled shows no card animations (theme level only; a
	// card turns its own off with rive_enabled).
	RiveLoopDisabled = "disabled"
)

// DefaultRiveLoop is the theme-level mode when neither the Admin panel
// nor the theme sets one.
const DefaultRiveLoop = RiveLoopVisible

// RiveLoops are the theme-level modes; CardRiveLoops are what a card may
// choose ("" follows the theme).
var (
	RiveLoops     = []string{RiveLoopVisible, RiveLoopAlways, RiveLoopHover, RiveLoopDisabled}
	CardRiveLoops = []string{RiveLoopVisible, RiveLoopHover, RiveLoopFocus, RiveLoopAlways}
)

// ValidRiveLoop checks a theme-level mode; ValidCardRiveLoop a card's
// ("" = follow the theme).
func ValidRiveLoop(v string) bool     { return oneOf(v, RiveLoops) }
func ValidCardRiveLoop(v string) bool { return v == "" || oneOf(v, CardRiveLoops) }

// MaxRiveStateLen bounds a state machine name.
const MaxRiveStateLen = 64

// DefaultRiveState is the state machine a card animation plays when the
// card doesn't name one (and the file has it).
const DefaultRiveState = "card"

// CleanRiveState trims a card's state machine name and checks it:
// letters, digits, spaces, "-" and "_", at most 64 characters; "" means
// DefaultRiveState.
func CleanRiveState(s string) (string, error) {
	s = strings.TrimSpace(s)
	if len(s) > MaxRiveStateLen {
		return "", fmt.Errorf("the state machine name is longer than %d characters", MaxRiveStateLen)
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == ' ', r == '-', r == '_':
		default:
			return "", fmt.Errorf("state machine name %q may only use letters, digits, spaces, - and _", s)
		}
	}
	return s, nil
}

// CardRive is how one card's animation is set up, the same for Caddy
// services and custom cards.
type CardRive struct {
	// Asset is the .riv reference (see CleanRiveAsset); "" for none.
	Asset string
	// Loop is the card's playback mode (see CardRiveLoops); "" follows
	// the theme-level setting.
	Loop string
	// Disabled turns the card's animation off while keeping its other
	// settings (rive_enabled = 0 in the database).
	Disabled bool
	// State is the state machine to play; "" = DefaultRiveState.
	State string
}

// EffectiveLoop works out how the card's animation plays given the
// theme-level mode: "" means it doesn't (no asset, turned off on the
// card, or the theme says disabled and the card doesn't choose).
func (c CardRive) EffectiveLoop(themeLoop string) string {
	if c.Asset == "" || c.Disabled {
		return ""
	}
	if c.Loop != "" {
		return c.Loop
	}
	if !ValidRiveLoop(themeLoop) {
		themeLoop = DefaultRiveLoop
	}
	if themeLoop == RiveLoopDisabled {
		return ""
	}
	return themeLoop
}

// Rive returns a service's animation settings. A card set up before
// playback modes existed (no rive_loop) keeps its explicit focus or
// always trigger.
func (s Service) Rive() CardRive {
	loop := s.RiveLoop
	if loop == "" && (s.RiveTrigger == RiveLoopFocus || s.RiveTrigger == RiveLoopAlways) {
		loop = s.RiveTrigger
	}
	return CardRive{Asset: s.RiveAsset, Loop: loop, Disabled: s.RiveDisabled, State: s.RiveState}
}

// SetRive stores r on the service (clearing the old trigger, which
// rive_loop replaces).
func (s *Service) SetRive(r CardRive) {
	s.RiveAsset, s.RiveLoop, s.RiveDisabled, s.RiveState = r.Asset, r.Loop, r.Disabled, r.State
	s.RiveTrigger = ""
}

// Rive returns a custom card's animation settings.
func (c CustomCard) Rive() CardRive {
	return CardRive{Asset: c.RiveAsset, Loop: c.RiveLoop, Disabled: c.RiveDisabled, State: c.RiveState}
}

// SetRive stores r on the custom card.
func (c *CustomCard) SetRive(r CardRive) {
	c.RiveAsset, c.RiveLoop, c.RiveDisabled, c.RiveState = r.Asset, r.Loop, r.Disabled, r.State
}

// validate checks a stored card animation setup.
func (r CardRive) validate(what string) error {
	if _, err := CleanRiveAsset(r.Asset); err != nil {
		return fmt.Errorf("%s rive_asset: %w", what, err)
	}
	if !ValidCardRiveLoop(r.Loop) {
		return fmt.Errorf("%s rive_loop %q must be empty (follow the theme) or one of %s", what, r.Loop, strings.Join(CardRiveLoops, ", "))
	}
	if st, err := CleanRiveState(r.State); err != nil || st != r.State {
		if err == nil {
			err = fmt.Errorf("state machine name %q has spaces around it", r.State)
		}
		return fmt.Errorf("%s rive_state: %w", what, err)
	}
	return nil
}
