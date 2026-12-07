// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPythonSitecustomizeStaysPython2Parseable is the property the file's own
// header claims and the reason it is written the way it is: it lands on the
// PYTHONPATH of every Python process on the host, so an interpreter this
// distribution does not support must still be able to parse it and fail
// quietly rather than die with a SyntaxError.
func TestPythonSitecustomizeIsSelfConsistent(t *testing.T) {
	path := filepath.Join("..", "..", "packaging", "common", "python", "sitecustomize.py")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	source := string(data)

	// The PEP-263 declaration has to stay within the first two lines or a
	// Python 2 interpreter rejects the file before running any of it.
	lines := strings.SplitN(source, "\n", 3)
	if !strings.Contains(lines[0], "coding:") && !strings.Contains(lines[1], "coding:") {
		t.Error("the encoding declaration must stay on the first or second line")
	}

	// f-strings and other Python 3 only syntax would defeat the point.
	for _, banned := range []string{`f"`, "f'", ":=", "async def"} {
		if strings.Contains(source, banned) {
			t.Errorf("source contains %q, which Python 2.7 cannot parse", banned)
		}
	}

	// The wrapper exists to execute the vendored bootstrap; a build that
	// stages it without that path would produce a package that instruments
	// nothing.
	if !strings.Contains(source, "sitecustomize.py") || !strings.Contains(source, "injector") {
		t.Error("the wrapper no longer references the vendored bootstrap path")
	}

	// Both placeholders must survive, because the build fails on any that is
	// left unexpanded and silently ships nothing if they are removed.
	for _, placeholder := range []string{"@PACKAGE_NAME@", "@PACKAGE_VERSION@"} {
		if !strings.Contains(source, placeholder) {
			t.Errorf("missing %s", placeholder)
		}
	}
}
