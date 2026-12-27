# Clipboard Router

Route clipboard content between browser conversations and local workflows.

## Source overview

The workspace includes `internal/`, `tests/`.

See `package.json`, `go.mod` for dependencies and toolchain settings.

This source snapshot is under review. Some assets, datasets and local configuration may be absent. The checks below cover selected components. Full runtime behavior remains unverified.

## Local data

Keep personal workspaces, browser profiles, credentials, backups and exports outside this checkout. Use fictional test inputs. Review changes in a separate copy before sharing. Ignore rules cannot protect tracked files.


## Source checks

- The extension tests ran with Node. Go 1.27.5 built both Windows executables. Run go test ./... and python scripts/build.py --out ../clipboard-build from a fresh copy. The output folder must be new.

## License

Source-available evaluation. See the root license file for the applicable terms. Third-party material retains its own terms.
