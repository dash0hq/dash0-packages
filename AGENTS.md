# Agent instructions

## Go formatting

Run `make fmt` after editing Go code, and `make lint` before committing. CI
runs `make lint`, which fails on any file `gofmt -l` lists.

## deb and rpm

This repository builds every package in both formats. Wherever code, tests,
comments or documentation treat the two formats differently, keep each
format's material together and put deb first, then rpm. Do not interleave them.

- Prose: describe the deb behaviour (Debian policy, apt, dpkg) before the rpm
  behaviour (Fedora guidelines, dnf, rpm), in its own sentence or paragraph.
- Tables and lists: deb rows or items come before rpm ones.
- Code: in a branch on the format, handle deb first. In a list of
  per-format values, such as a map or a slice, list deb entries first.
- Names that come in pairs, such as `debOnly` and `rpmOnly`, are declared and
  used in that order.

Material that applies to only one format, such as an rpm-only header field,
does not need a deb counterpart just to satisfy the order.

## Markdown

The Markdown files under `packaging/common/` are published on the Dash0
website. Write them with one sentence per line, and do not wrap a sentence at
a fixed width, however long it is.

- A paragraph is its sentences on consecutive lines, followed by a blank line.
- In a list item, the first sentence follows the marker, and each further
  sentence goes on its own line, indented to align with the first.
- In a blockquote or a GitHub note, each sentence goes on its own `> ` line.
- Code blocks, tables and headings keep their own formatting.
- Do not start a line with a number followed by a period, such as `0.`, since
  Markdown reads that as a numbered list. Keep the number on the line of the
  sentence it belongs to.

When editing a paragraph, reflow the sentences you touch to this format, even
if the rest of the file still wraps differently.

### Language package pages

The five language READMEs (`dotnet`, `java`, `nodejs`, `python`, `ruby`) use
the same sections, with the same titles, in this order. A section with nothing
to say for one language still appears, and says so.

1. Compatibility, a table of the supported runtime versions and
   architectures, linking the requirements in the distribution's docs
2. Setup with the injector
3. Setup without the injector
4. Configuration, ending with the subsection Declarative configuration,
   which has the subsections Supported environment variables, Unsupported
   environment variables, and Resource detectors
5. Resource attributes: only the `dash0.package.*` attributes, which the
   package sets, and a link to the distribution's Resource detection page,
   which owns every other resource attribute and the service name
6. Conditional instrumentation
7. Installed files
8. Dependencies
9. Versioning
10. Reverting to the upstream package
11. Source

- They document what a user of the package needs to install, configure,
  debug or remove it. How the package is built, and why, goes in
  `CONTRIBUTING.md` under "Notes on individual packages".
- Text that is the same for every language, such as the conffile behavior and
  the propagators, is written once, in "Configuration" in
  `packaging/common/README.md`, and the language pages link to it.
- A change to one language page that applies to the others is made on all
  five in the same change.

Every package page, the language pages and the `injector`, `keyring` and
`opentelemetry` ones, has an "Installed files" section, a table of every path
the package installs, documentation and license files included, with what each
one is for, and a "Dependencies" section, a table of the package's relations.

## Feature matrix

`docs/features.md` is generated from `docs/features.yaml`. Edit the YAML,
never the Markdown, then run `make features`; `make test` fails while the two
disagree. The header of `features.yaml` explains the format.

The matrix is for the people working on this repository, not for users, so
it stays out of `packaging/common/` and out of the website sync. A user-facing
fact it records belongs on the language pages.

A row tied to an `otel-config.yaml` entry follows the shipped files on its
own. Every other value records what a distribution's code does, so when a
distribution pin moves, check that release for changes to those rows, and
update the versions listed in the header.
