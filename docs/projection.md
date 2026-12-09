# Capability projection

The `capabilities` block of the descriptor is a defined projection of what a connector reports, not a copy of the wire response. `connector-check` applies the projection to the answer of the running image and compares it with the block in `connector.yaml`.

- **v1:** from each element of the array that `GET /v1` returns, take `functionGroupCode` as `code` and `kinds`; drop `endPoints` and every other field. Sort groups by `code`, sort and de-duplicate `kinds`; merge two elements with the same code.
- **v2:** from `interfaces` of `GET /v2/info` take `code`, `version`, `features`; from `connector` take only `id`, returned separately. Sort interfaces by `code` then `version`; sort and de-duplicate `features`; a missing `features` equals an empty list.
- A generation with no groups or interfaces projects to nil.

A body that is not valid JSON, whose v1 elements or v2 interfaces are not objects, or that has an object where an array is expected, is an error. So is a `GET /v2/info` body without `connector.id`, without the `interfaces` array, or with an interface that has no `code` or no `version`.

`connector-check` reads only the answers of the two endpoints it asks for. A `404` means the connector does not offer that generation. When `GET /v1` answered `200`, a `5xx` from `GET /v2/info` also means v2 is not offered, because v1 Java connectors answer unknown paths with `500`; `connector-check` prints a warning so that a dual connector failing at that moment stays visible. Otherwise a redirect or any status other than `200` and `404` is an error, and so is a `404` on both.
