# Clipboard Router · Current scope

Route clipboard content between browser conversations and local Windows workflows.

The browser extension requests native messaging, storage and active-tab access. Tabs access is optional. Start with a separate browser profile and fictional clipboard data.

## Validation boundaries

Start with the [source instructions](../README.md) and the [example or implementation](../edge-extension/manifest.json). Compare the observed result with the expected behavior before relying on it.

Use Go and Node on Windows. To build the two executables, run `python scripts/build.py --out ../clipboard-build` with a new output directory.

Run `python scripts/check-public-source.py` with Python 3.10 or later for an offline link and inventory check. It does not install dependencies, start a service or validate application behavior.

## Test references

- [`tests/controller.test.js`](../tests/controller.test.js)
- [`tests/permissions.test.js`](../tests/permissions.test.js)

## Reporting results

Record the commit, operating system, tool versions, exact command and observed output. Distinguish source checks from interactive use, installation and release qualification. Mark checks that require unavailable inputs as unverified.
