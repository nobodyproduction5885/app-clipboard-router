# Clipboard Router

**Developer tool** · Source under review

Route clipboard content between browser conversations and local Windows workflows.

[Current scope](docs/STATUS.md) · [Security](SECURITY.md) · [Contributing](CONTRIBUTING.md)

## Try a small example

Start with [`edge-extension/manifest.json`](edge-extension/manifest.json).

Check the requested grants, use fictional text and compare destination and clipboard history. Revoke optional tab access after testing. Building Go executables does not register a native host.

## Scope and data

The browser extension requests native messaging, storage and active-tab access. Tabs access is optional. Start with a separate browser profile and fictional clipboard data.

Use fictional inputs in a separate workspace. Keep credentials, personal data, exports and backups outside the checkout.

## Check the source

Use Node 24.18 or a compatible later 24.x release and npm. See [package scripts](package.json) for the available checks. Start in a clean checkout at the repository root.

```sh
npm ci --ignore-scripts
npm test
go test ./...
```

Use Go and Node on Windows. To build the two executables, run `python scripts/build.py --out ../clipboard-build` with a new output directory.

These checks cover selected components. See [validation boundaries](docs/STATUS.md) before using the results to assess a release.

## License

[Source-available evaluation](LICENSE-NOTICE.md) applies to the original project material. Third-party components retain their own terms.
