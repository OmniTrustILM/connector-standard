# Samples of `GET /v1` and `GET /v2/info`

Hand-made samples of the wire format, not captured from any real connector.

| Fixture connector | `GET /v1` | `GET /v2/info` |
|---|---|---|
| example-v2-connector | 404, body in `example-v2-connector-v1-body.txt` | 200, `example-v2-connector-v2.json` |
| example-authority-connector | 200, `example-authority-connector-v1.json` | 500, body in `example-authority-connector-v2-body.txt` (not 404) |
| example-dual-connector | 200, `example-dual-connector-v1.json` | 200, `example-dual-connector-v2.json` |
