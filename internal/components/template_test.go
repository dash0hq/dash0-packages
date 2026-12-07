// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func expand(t *testing.T, content string, replacements map[string]string) (string, error) {
	t.Helper()

	dir := t.TempDir()
	src := filepath.Join(dir, "in")
	dst := filepath.Join(dir, "out")
	if err := os.WriteFile(src, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := expandTemplate(src, dst, replacements); err != nil {
		return "", err
	}
	out, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	return string(out), nil
}

func TestExpandTemplateSubstitutes(t *testing.T) {
	got, err := expand(t,
		"name=@PACKAGE_NAME@ version=@PACKAGE_VERSION@ again=@PACKAGE_NAME@\n",
		map[string]string{"PACKAGE_NAME": "dash0-nodejs", "PACKAGE_VERSION": "4.2.13-1"})
	if err != nil {
		t.Fatal(err)
	}

	want := "name=dash0-nodejs version=4.2.13-1 again=dash0-nodejs\n"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestExpandTemplateRejectsLeftoverPlaceholder(t *testing.T) {
	// A literal @PACKAGE_VERSION@ in a resource attribute would be reported as
	// telemetry for the life of the package, so it must fail the build.
	_, err := expand(t, "version=@PACKAGE_VERSION@\n", map[string]string{"PACKAGE_NAME": "x"})
	if err == nil {
		t.Fatal("want error, got nil")
	}
	if !strings.Contains(err.Error(), "@PACKAGE_VERSION@") {
		t.Errorf("error should name the placeholder, got %v", err)
	}
}

func TestExpandTemplateLeavesOrdinaryAtSignsAlone(t *testing.T) {
	got, err := expand(t,
		"require('@dash0/opentelemetry'); // support@dash0.com\n",
		map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "@dash0/opentelemetry") || !strings.Contains(got, "support@dash0.com") {
		t.Errorf("content was altered: %q", got)
	}
}

func TestExpandTemplateMissingSource(t *testing.T) {
	dir := t.TempDir()
	err := expandTemplate(filepath.Join(dir, "absent"), filepath.Join(dir, "out"), nil)
	if err == nil {
		t.Fatal("want error, got nil")
	}
}
