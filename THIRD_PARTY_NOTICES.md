# Third-party notices

gitness is an independent reimplementation. It isn't affiliated with, endorsed by or
sponsored by GitLab B.V. "GitLab" is a trademark of GitLab B.V.

Two parts derive from GitLab Community Edition, so that an existing instance can be taken
over as it is. No code of GitLab's `ee/` directory is used.

* `gitness-db/migrations/V1__gitlab_schema.sql`: the database schema (`db/structure.sql`).
* `gitness-api/internal/ci/templates/`: the CI/CD templates (`lib/gitlab/ci/templates`).

The icons of the files come from the package [`@gitlab/svgs`](https://www.npmjs.com/package/@gitlab/svgs),
a dependency of `gitness-ui`. The logos it has remain the property of their owners.

They are distributed under the MIT License:

> Copyright (c) 2011-present GitLab B.V.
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

## The terminal of the Web IDE

`python` is [Pyodide](https://github.com/pyodide/pyodide) 314.0.8, under the Mozilla Public License 2.0, as it is published
in the package [`pyodide`](https://www.npmjs.com/package/pyodide). It has CPython, Copyright (c) 2001 Python Software Foundation,
under the [PSF License](https://docs.python.org/3/license.html).

`awk` is [GoAWK](https://github.com/benhoyt/goawk), Copyright (c) 2022 Ben Hoyt, under the MIT License above.
`wasm_exec.js` comes from [Go](https://go.dev), Copyright 2009 The Go Authors, under its BSD 3-Clause license.

## scion

The scion projects follow the protocol of [CarterT27/scion](https://github.com/CarterT27/scion), an independent
implementation in Rust of the source control which Anthropic describes in
[Redesigning source control](https://www.anthropic.com/research/redesigning-source-control). Neither that project nor
gitness is affiliated with, endorsed by or sponsored by Anthropic.

These files come from it, in `gitness-api/internal/scion` and in its copy `gitness-cli/scion`:

* `scionpb/scion.proto`, unchanged, and the Go code made from it.
* `testdata/golden.json`: its reference vectors.
* `id.go`, `object.go` and `merge.go`: its formats and its merge algorithms, rewritten in Go.

They are under the Apache License 2.0, a copy of which is in the `LICENSE` file of these directories.
