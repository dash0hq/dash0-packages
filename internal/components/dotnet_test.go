// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"testing"

	"github.com/open-telemetry/opentelemetry-packaging/packaging/builder"
)

func TestDotnetResourceAttributes(t *testing.T) {
	got := dotnetResourceAttributes(builder.Config{Version: "1.1.0", Release: "2"})
	want := "# Written by the dash0-dotnet-autoinstrumentation package; replaced on upgrade.\n" +
		"dash0.package.name=dash0-dotnet-autoinstrumentation\n" +
		"dash0.package.version=1.1.0-2\n"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}
