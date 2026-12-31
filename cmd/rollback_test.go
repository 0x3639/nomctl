package cmd

import (
	"testing"

	"github.com/spf13/pflag"

	"github.com/0x3639/nomctl/internal/rollback"
)

func TestRollbackOptions(t *testing.T) {
	flags := rollbackCmd.Flags()
	reset := func() {
		flags.VisitAll(func(f *pflag.Flag) {
			if err := f.Value.Set(f.DefValue); err != nil {
				t.Fatal(err)
			}
			f.Changed = false
		})
	}
	t.Cleanup(reset)
	for _, tc := range []struct {
		name    string
		args    []string
		want    rollback.Options
		wantErr bool
	}{
		{"momentums", []string{"100"}, rollback.Options{Momentums: 100}, false},
		{"height", []string{"--height", "42", "--dry-run"}, rollback.Options{Height: 42, DryRun: true}, false},
		{"maintenance", []string{"5", "--rebuild-cache", "--compact"}, rollback.Options{Momentums: 5, RebuildCache: true, Compact: true}, false},
		{"nothing", nil, rollback.Options{}, true},
		{"both", []string{"5", "--height", "42"}, rollback.Options{}, true},
		{"zero momentums", []string{"0"}, rollback.Options{}, true},
		{"zero height", []string{"--height", "0"}, rollback.Options{}, true},
		{"not a number", []string{"ten"}, rollback.Options{}, true},
		{"overflow", []string{"18446744073709551616"}, rollback.Options{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reset()
			if err := flags.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			got, err := rollbackOptions(rollbackCmd, flags.Args())
			if (err != nil) != tc.wantErr || (err == nil && got != tc.want) {
				t.Fatalf("options = %+v, %v", got, err)
			}
		})
	}
}

// The printed resume command has to work on an offline or small server.
func TestRollbackSkipsPreflight(t *testing.T) {
	if rollbackCmd.Annotations[annotationRoot] != "true" || rollbackCmd.Annotations[annotationNoPreflight] != "true" {
		t.Fatalf("annotations = %v", rollbackCmd.Annotations)
	}
}
