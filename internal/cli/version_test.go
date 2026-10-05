package cli

import (
	"runtime"
	"testing"
)

func TestBuildVersionPrefersStampedValues(t *testing.T) {
	oldV, oldC := Version, Commit
	defer func() { Version, Commit = oldV, oldC }()
	Version, Commit = "1.2.3", "abc1234"
	v := buildVersion()
	if v.Version != "1.2.3" || v.Commit != "abc1234" || v.Platform != runtime.GOOS+"/"+runtime.GOARCH {
		t.Fatalf("got %+v", v)
	}
}
