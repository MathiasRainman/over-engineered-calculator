# Vendored files

`htmx.min.js` and `pico.min.css` are copied unchanged from their upstream
releases; they are not built here and must not be edited. To update one,
download the new file, check its sha256, and change its lines below in the
same change. Everything else in this directory is the site's own code;
its tests are in [`../jstest/`](../jstest/) (`node --test`), outside this
embedded directory.

| | |
| --- | --- |
| Package | htmx |
| Version | 2.0.11 |
| Source | <https://github.com/bigskysoftware/htmx/releases/download/v2.0.11/htmx.min.js> |
| sha256 | `d6fdc75f204e6bdefa99b69bf1e6d4ac69b8a364f77929f45c13476b4000f717` |
| Licence | Zero-Clause BSD (0BSD), copied below from the release's `LICENSE` |

The release asset and `dist/htmx.min.js` in the `v2.0.11` tag have the same
sha256. Check it with:

```sh
sha256sum internal/web/static/htmx.min.js internal/web/static/pico.min.css
```

| | |
| --- | --- |
| Package | Pico CSS |
| Version | 2.1.1 |
| Source | <https://raw.githubusercontent.com/picocss/pico/v2.1.1/css/pico.min.css> |
| sha256 | `fbc9a63fc9fc9f72d12fd7fc9806e11fa9f77ae4f9cad146b27003a1119ba3db` |
| Licence | MIT, copied below from the `v2.1.1` tag's `LICENSE.md` |

## Licence of htmx

```
Zero-Clause BSD
=============

Permission to use, copy, modify, and/or distribute this software for
any purpose with or without fee is hereby granted.

THE SOFTWARE IS PROVIDED “AS IS” AND THE AUTHOR DISCLAIMS ALL
WARRANTIES WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES
OF MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE
FOR ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY
DAMAGES WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS, WHETHER IN
AN ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING OUT
OF OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS SOFTWARE.
```

## Licence of Pico CSS

```
MIT License

Copyright (c) 2019-2024 Pico

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```
