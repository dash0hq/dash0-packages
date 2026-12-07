// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"fmt"
	"os"
	"regexp"
	"strings"
)

// placeholder matches an unexpanded @NAME@, deliberately not matching across
// whitespace so an ordinary "@" in prose or an email address is left alone.
var placeholder = regexp.MustCompile(`@[A-Z][A-Z0-9_]*@`)

// expandTemplate copies src to dst, substituting @NAME@ placeholders.
//
// It uses the same @NAME@ convention as the man page templates upstream
// renders, so a reader of packaging/common/ sees one placeholder syntax. An
// unsubstituted placeholder is an error rather than something that ships: a
// literal "@PACKAGE_VERSION@" in a resource attribute would be reported as
// telemetry for the lifetime of the package.
func expandTemplate(src, dst string, replacements map[string]string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return fmt.Errorf("reading template: %w", err)
	}

	out := string(data)
	for name, value := range replacements {
		out = strings.ReplaceAll(out, "@"+name+"@", value)
	}

	if leftover := placeholder.FindString(out); leftover != "" {
		return fmt.Errorf("%s: unsubstituted placeholder %s", src, leftover)
	}

	return os.WriteFile(dst, []byte(out), 0o644)
}
