# Vendored Rive web runtime

These files are the unmodified `rive.js`, `rive.wasm` and
`rive_fallback.wasm` from the npm package
[`@rive-app/canvas-lite`](https://www.npmjs.com/package/@rive-app/canvas-lite)
version **2.50.0** (MIT licence, see `LICENSE`, from
[rive-app/rive-wasm](https://github.com/rive-app/rive-wasm)). They're served
by Outpost Hub itself, so the animated badge works without internet access
and no CDN is contacted.

npm tarball SHA-1 (`dist.shasum`): `f0b0a9425b71a7dbd7bc1ecfe4c194b87b9809ad`

| File | SHA-256 |
|---|---|
| rive.js | `bf636a877e3d8b1771f1c1d409c1dcf2ef33b942e37100c0bfc060aa990d917d` |
| rive.wasm | `7c53d12daa558e441ce38b74e7b955d4623988b30d407ac99f9d71e212c13f24` |
| rive_fallback.wasm | `e1a3fcdc6f90ebc9f8c3256502e18f29d3b6f817f570bee60ff53dbb27f101ba` |

To update: `npm pack @rive-app/canvas-lite@<version>`, check the tarball's
SHA-1 against `npm view @rive-app/canvas-lite@<version> dist.shasum`, copy
the three files here, and set `RiveRuntimeVersion` in `web/web.go` (the
runtime URL includes it, so browsers fetch the new files).
