# Third-party notices

呦呦 YOUYOU is released under the [MIT License](LICENSE). It depends on open-source
packages and integrates with model/runtime assets that remain under their own
licenses. The locked dependency inventories are `go.mod` / `go.sum` and
`frontend/package.json` / `frontend/package-lock.json`; each dependency's own
license and notice files apply.

## Speech recognition integration

The local speech recognition design in `internal/voice` (sherpa-onnx C API
loading, SenseVoice resource identities, WAV preprocessing and verified download
approach) was adapted from an earlier reference implementation owned by the
same copyright holder. That reference is not bundled with this repository and
is distributed under the MIT License:

> MIT License
>
> Copyright (c) 2026 snowtraces
>
> Permission is hereby granted, free of charge, to any person obtaining a copy
> of this software and associated documentation files (the "Software"), to deal
> in the Software without restriction, including without limitation the rights
> to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
> copies of the Software, and to permit persons to whom the Software is
> furnished to do so, subject to the following conditions:
>
> The above copyright notice and this permission notice shall be included in all
> copies or substantial portions of the Software.
>
> THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
> IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
> FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
> AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
> LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
> OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
> SOFTWARE.

## Model and runtime assets

SenseVoice Small and sherpa-onnx are downloaded only at the user's request from
fixed upstream revisions/releases. They are not bundled in this repository, and
their upstream licenses apply:

- [sherpa-onnx](https://github.com/k2-fsa/sherpa-onnx) v1.13.8 runtime releases.
- [SenseVoice Small model files](https://www.modelscope.cn/models/xiaowangge/sherpa-onnx-sense-voice-small)
  used through the fixed ModelScope revision listed in [docs/guides/voice.md](docs/guides/voice.md).

The speech assets total roughly 250 MiB on first preparation. Automated tests
use small fake assets only and do not download the real model or runtime.

## Other dependencies

Go modules (including Wails and the pure-Go SQLite driver) and npm packages
(including React, Vite and `@wailsio/runtime`) retain their respective copyright
and license terms. When distributing a modified binary, review the licenses of
the locked dependency versions and any new transitive dependencies you add.
