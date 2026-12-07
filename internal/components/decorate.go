// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"github.com/goreleaser/nfpm/v2/files"
	"github.com/open-telemetry/opentelemetry-packaging/packaging/builder"
)

// decorator applies a rule to a component, for example owning the parents of
// its payload.
type decorator func(builder.Component) builder.Component

// decorateAll applies each decorator, in order, to every component, so a
// component added to All follows every rule without having to opt in.
func decorateAll(comps []builder.Component, decorators ...decorator) []builder.Component {
	for i := range comps {
		for _, decorate := range decorators {
			comps[i] = decorate(comps[i])
		}
	}
	return comps
}

// decorateContents returns comp with fn applied to the contents its
// ContentsFunc builds. fn may return a cleanup of its own, which runs before
// comp's.
func decorateContents(
	comp builder.Component,
	fn func(cfg builder.Config, contents files.Contents) (files.Contents, func(), error),
) builder.Component {
	contentsFunc := comp.ContentsFunc
	comp.ContentsFunc = func(cfg builder.Config) (files.Contents, func(), error) {
		contents, cleanup, err := contentsFunc(cfg)
		if err != nil {
			return contents, cleanup, err
		}
		contents, ownCleanup, err := fn(cfg, contents)
		return contents, chainCleanup(ownCleanup, cleanup), err
	}
	return comp
}

// chainCleanup returns a cleanup that runs each non-nil cleanup in order.
func chainCleanup(cleanups ...func()) func() {
	return func() {
		for _, cleanup := range cleanups {
			if cleanup != nil {
				cleanup()
			}
		}
	}
}
