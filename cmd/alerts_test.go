package cmd

import (
	"strings"
	"testing"

	"github.com/0x3639/nomctl/internal/node"
	"github.com/0x3639/nomctl/internal/update"
	"github.com/0x3639/nomctl/internal/validator"
)

func TestNodeUpdateFollowsTheInstalledNode(t *testing.T) {
	const remote = "deadbeef1234567"
	release := update.Check{NodeValidator: validator.KindGoZenon, ReleaseLatest: "v1.0.0"}
	branch := update.Check{NodeValidator: validator.KindLegacy, NodeBranch: "master", NodeRemote: remote}
	for _, tc := range []struct {
		name    string
		check   update.Check
		running node.ProcessInfo
		behind  bool
		release bool
	}{
		{"newer release", release, node.ProcessInfo{Version: "v1.0.0-rc1", Commit: "4afd420"}, false, true},
		{"current release", release, node.ProcessInfo{Version: "v1.0.0", Commit: "4afd420"}, false, false},
		{"branch moved", branch, node.ProcessInfo{Version: "v0.0.10", Commit: "4afd420"}, true, false},
		{"branch unchanged", branch, node.ProcessInfo{Version: "v0.0.10", Commit: "deadbee"}, false, false},
		{"running commit unknown", branch, node.ProcessInfo{}, false, false},
	} {
		behind, line := nodeUpdate(tc.check, tc.running)
		if behind != tc.behind || (line != "") != tc.release {
			t.Errorf("%s: behind = %v, release = %q", tc.name, behind, line)
		}
		if tc.release && !strings.HasSuffix(line, "upgrade-node --release") {
			t.Errorf("%s: %q does not name the release upgrade", tc.name, line)
		}
	}
}
