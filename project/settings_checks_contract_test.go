package project

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type settingsWithLimit struct{ limit int }

func (settingsWithLimit) Validate() error { return nil }

type settingsAwareApp struct{}

func (settingsAwareApp) Name() string { return "limits" }

func (settingsAwareApp) SettingsChecks(settings Settings) []Check {
	return []Check{{
		Name: "limit",
		Run: func(context.Context) error {
			if settings.(settingsWithLimit).limit < 1 {
				return errors.New("limit must be positive")
			}
			return nil
		},
	}}
}

func TestCheckHandsTheProjectSettingsToSettingsAwareApps(t *testing.T) {
	good, err := New(settingsWithLimit{limit: 3}, settingsAwareApp{})
	if err != nil {
		t.Fatal(err)
	}
	if err := good.Check(context.Background()); err != nil {
		t.Fatalf("valid settings: %v", err)
	}
	bad, err := New(settingsWithLimit{limit: 0}, settingsAwareApp{})
	if err != nil {
		t.Fatal(err)
	}
	err = bad.Check(context.Background())
	if !errors.Is(err, ErrCheckFailed) || !strings.Contains(err.Error(), "limits.limit: limit must be positive") {
		t.Fatalf("invalid settings: %v", err)
	}
}
