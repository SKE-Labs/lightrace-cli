package cmd

import "testing"

func TestStartCmdPullFlagDefault(t *testing.T) {
	f := startCmd.Flags().Lookup("pull")
	if f == nil {
		t.Fatalf("expected --pull flag to be registered")
	}
	if got := f.DefValue; got != "missing" {
		t.Fatalf("expected default pull value 'missing', got %q", got)
	}
	if f.Usage == "" {
		t.Fatalf("expected usage for --pull flag")
	}
}

func TestStartCmdExcludeFlag(t *testing.T) {
	f := startCmd.Flags().Lookup("exclude")
	if f == nil {
		t.Fatalf("expected --exclude flag")
	}
}

func TestStartCmdIgnoreHealthFlag(t *testing.T) {
	f := startCmd.Flags().Lookup("ignore-health-check")
	if f == nil {
		t.Fatalf("expected --ignore-health-check flag")
	}
}
