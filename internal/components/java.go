// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/goreleaser/nfpm/v2/files"
	"github.com/open-telemetry/opentelemetry-packaging/packaging/builder"

	"github.com/dash0hq/dash0-packages/internal/fetch"
)

const (
	javaName        = "java"
	javaPackageName = "dash0-java-autoinstrumentation"

	javaOwner = "dash0hq"
	javaRepo  = "opentelemetry-java-distribution"

	javaAgentFileName = "opentelemetry-javaagent.jar"

	// javaAssetLabel names the agent jar's digest in release.txt. The asset
	// name carries the version, so it cannot serve as the label.
	javaAssetLabel = "javaagent"

	javaAttributesFileName = "dash0-resource-attributes.properties"
)

var javaReleaseAPI = fetch.APIGitHub

var Java = builder.Component{
	Name:         javaName,
	PackageName:  javaPackageName,
	Description:  "Dash0 OpenTelemetry Java Auto-Instrumentation",
	Noarch:       true,
	Relations:    replaces(javaName),
	ContentsFunc: javaContents,
}

func javaContents(cfg builder.Config) (files.Contents, func(), error) {
	staging, err := os.MkdirTemp("", "dash0-java-*")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { os.RemoveAll(staging) }

	commonDir := commonDir(cfg, javaName)

	pin, err := fetch.ReadReleasePin(filepath.Join(commonDir, "release.txt"))
	if err != nil {
		return nil, cleanup, fmt.Errorf("java: %w", err)
	}
	tag, err := fetch.ContentVersion(pin.Version)
	if err != nil {
		return nil, cleanup, fmt.Errorf("java: %w", err)
	}
	digest, err := pin.AssetSHA256(javaAssetLabel)
	if err != nil {
		return nil, cleanup, fmt.Errorf("java: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), fetch.DefaultTimeout)
	defer cancel()

	treeDir := filepath.Join(staging, "java")
	jar := filepath.Join(treeDir, javaAgentFileName)

	asset := javaAssetName(tag)
	fmt.Printf("  Fetching %s from %s/%s %s\n", asset, javaOwner, javaRepo, tag)
	if err := fetch.GitHubRelease(ctx, fetch.GitHubReleaseOptions{
		Owner:    javaOwner,
		Repo:     javaRepo,
		Tag:      tag,
		Asset:    asset,
		SHA256:   digest,
		DestFile: jar,
		Mode:     0o644,
		Token:    fetch.GitHubToken(),
		API:      javaReleaseAPI,
	}); err != nil {
		return nil, cleanup, fmt.Errorf("fetching the Java agent jar: %w", err)
	}

	if err := expandTemplate(
		filepath.Join(commonDir, javaAttributesFileName),
		filepath.Join(treeDir, javaAttributesFileName),
		map[string]string{
			"PACKAGE_NAME":    javaPackageName,
			"PACKAGE_VERSION": PackageVersion(cfg),
		}); err != nil {
		return nil, cleanup, err
	}

	manPage, err := builder.GenerateManPage(cfg, staging,
		filepath.Join(commonDir, "opentelemetry-java.8.tmpl"))
	if err != nil {
		return nil, cleanup, err
	}

	return files.Contents{
		builder.Tree(treeDir, javaInstallDir),
		builder.RegularFile(filepath.Join(commonDir, "injector.conf"),
			injectorConfigDir+"/conf.d/java.conf", 0o644),
		builder.ConfigFile(filepath.Join(commonDir, "otel-config.yaml"),
			javaConfigDir+"/otel-config.yaml"),
		builder.RegularFile(manPage, "/usr/share/man/man8/opentelemetry-java.8.gz", 0o644),
		builder.RegularFile(filepath.Join(commonDir, "README.md"),
			"/usr/share/doc/"+javaPackageName+"/README.md", 0o644),
	}, cleanup, nil
}

func javaAssetName(tag string) string {
	return "dash0-opentelemetry-javaagent-" + strings.TrimPrefix(tag, "v") + ".jar"
}
