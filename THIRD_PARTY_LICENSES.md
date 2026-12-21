# Third-Party Licenses & Notices

PingFin vendors the following third-party assets locally so the web UI works offline without external CDNs.

---

## TradingView Lightweight Charts™

- **Location:** `internal/web/static/vendor/lightweight-charts.standalone.production.js`
- **Project:** https://www.tradingview.com/lightweight-charts/
- **Copyright:** Copyright (c) 2026 TradingView, Inc.
- **License:** Apache License 2.0 (https://www.apache.org/licenses/LICENSE-2.0)

### Attribution Notice

This product includes software developed by TradingView, Inc. (https://www.tradingview.com/).
Charts in PingFin are rendered using TradingView Lightweight Charts™.

---

## htmx

- **Location:** `internal/web/static/vendor/htmx.min.js`
- **Project:** https://htmx.org/
- **Copyright:** Copyright (c) 2020, Big Sky Software
- **License:** BSD 2-Clause "Simplified" License (https://opensource.org/licenses/BSD-2-Clause)

Redistribution and use in source and binary forms, with or without modification, are permitted provided that the following conditions are met:

1. Redistributions of source code must retain the above copyright notice, this list of conditions and the following disclaimer.
2. Redistributions in binary form must reproduce the above copyright notice, this list of conditions and the following disclaimer in the documentation and/or other materials provided with the distribution.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.

---

## IBM Plex Fonts (IBM Plex Sans & IBM Plex Mono)

- **Location:** `internal/web/static/fonts/ibm-plex-*.woff2`
- **Project:** https://github.com/IBM/plex
- **Copyright:** Copyright © 2017 IBM Corp.
- **License:** SIL Open Font License, Version 1.1 (https://openfontlicense.org/)

---

## Optional Runtime Dependencies (Not Vendored)

### yfinance

- **Usage:** Optional market data & fundamentals provider invoked via the embedded PEP 723 helper (`scripts/yfinance_fetch.py`) when `uv` or `PINGFIN_YFINANCE_CMD` is configured. Not vendored or bundled in PingFin binaries.
- **Project:** https://github.com/ranaroussi/yfinance
- **License:** Apache License 2.0 (https://www.apache.org/licenses/LICENSE-2.0)
- **Note:** `yfinance` is an unofficial library for accessing Yahoo Finance data and is not affiliated with, endorsed, or vetted by Yahoo, Inc. Users enabling `yfinance` mode are responsible for complying with Yahoo's terms of use.
