# Vendored Rive web runtime

These files are the unmodified `rive.js`, `rive.wasm` and
`rive_fallback.wasm` from the npm package
[`@rive-app/canvas-lite`](https://www.npmjs.com/package/@rive-app/canvas-lite)
version **2.57.1** (MIT licence, see `LICENSE`, from
[rive-app/rive-wasm](https://github.com/rive-app/rive-wasm)). They're served
by Outpost Hub itself, so the animations work without internet access
and no CDN is contacted.

npm tarball SHA-1 (`dist.shasum`): `4650c9a798f44833ff7a39f4aa24dcfdd7c9aa21`

| File | SHA-256 |
|---|---|
| rive.js | `a55fbc623054974492773e5658be98cfedc74cfd8916303f9f0ea6a79a6ecd9e` |
| rive.wasm | `73bdd77b4c89484cae544da3131c7b97017bf0d02f71a0c4a00ccc0bfb930ed4` |
| rive_fallback.wasm | `dbbc3f820ab00b4888717fdb3ea365a44ac60cc81284a3bb1611de195c4312cb` |

To update: `npm pack @rive-app/canvas-lite@<version>`, check the tarball's
SHA-1 against `npm view @rive-app/canvas-lite@<version> dist.shasum`, copy
the three files here, and set `RiveRuntimeVersion` in `web/web.go` (the
runtime URL includes it, so browsers fetch the new files).
