# literature-mcp

A small, stateless MCP server for academic writing: literature search and reference verification. It answers over Streamable HTTP on `/mcp` and is meant to sit behind LiteLLM's MCP gateway or be configured once in LibreChat for all logged-in users, so it has no per-person login: clients present a bearer token from `MCP_TOKENS`, and each token is rate limited. It keeps nothing but an in-memory cache of public metadata. A second MCP server on `/mcp/zotero` works with a person's own [Zotero](https://www.zotero.org) library: the person's Zotero API key comes with each request in a header that the client fills in per person (see [Zotero tools](#zotero-tools-mcpzotero)).

Sources: [OpenAlex](https://openalex.org) (search, works, citations; CC0), [Crossref](https://www.crossref.org) (DOIs, bibliographic matching), the DOI resolver [doi.org](https://doi.org) (BibTeX by content negotiation), optionally the [arXiv API](https://info.arxiv.org/help/api/) and [Semantic Scholar](https://api.semanticscholar.org). Together with the Overleaf MCP server (which reads a project's `.bib`) an assistant can check a thesis' bibliography: read `references.bib` from Overleaf, pass it to `check_bib`, fix what is `similar` or `not_found`, and fetch missing entries with `bibtex_for_doi`.

## Tools

The tools on `/mcp` are all read-only. Outputs are JSON (structured content plus the same JSON as text); empty fields are left out; lists show at most five authors and end with `et al. (N authors)`. Errors come back as tool results with `isError` and a plain sentence (for example `"x" is not a DOI, OpenAlex ID or arXiv ID`).

### `search_literature`

Search by keywords or title. Arguments: `query` (required), `year_from`, `year_to`, `type` (`article`, `conference-paper`, `review`, `book`, `book-chapter`, `preprint`, `dissertation`, `report`, `dataset`, `software`; OpenAlex only), `open_access_only`, `limit` (1 to 20, default 10), `source` (`openalex` default, `arxiv`, `semantic_scholar`, `all`: round-robin merged, duplicates by DOI, arXiv ID or title removed). When OpenAlex answers 429 (its daily budget is spent), the search falls back to Crossref and says so in `warnings`.

```json
{"query": "large language models hallucination detection", "year_from": 2023, "limit": 2}
```

```json
{"results": [{"title": "Unified Hallucination Detection for Multimodal Large Language Models", "authors": ["Xiang Chen", "Chenxi Wang", "Yida Xue", "Ningyu Zhang", "Xiaoyan Yang", "et al. (10 authors)"], "year": 2024, "venue": "Proceedings of the conference - Association for Computational Linguistics. Meeting", "type": "conference-paper", "doi": "10.18653/v1/2024.acl-long.178", "openalex_id": "W4402671735", "arxiv_id": "2402.03190", "cited_by": 187, "oa_url": "https://aclanthology.org/2024.acl-long.178.pdf", "url": "https://doi.org/10.18653/v1/2024.acl-long.178", "source": "openalex"}, "…"], "total": 5123, "sources": ["openalex"]}
```

### `get_work`

One work by `id`: a DOI (`10.1145/3065386`), a doi.org link, an OpenAlex ID (`W2626778328`) or an arXiv ID (`1706.03762`, `arXiv:1706.03762v5`, old style `hep-th/9901001`). Returns title, up to 20 authors, year, venue, volume, issue, pages, type, DOI, abstract (OpenAlex or Crossref, if there is one), citation count, open-access link, `references_count` and `retracted` if so. OpenAlex first, Crossref for DOIs OpenAlex does not know.

### `bibtex_for_doi`

`{"doi": "10.1038/nature14539"}` gives

```json
{"key": "lecun2015deep", "bibtex": "@article{lecun2015deep,\n  title = {Deep learning},\n  volume = {521},\n  issn = {1476-4687},\n  doi = {10.1038/nature14539},\n  number = {7553},\n  journal = {Nature},\n  publisher = {Springer Science and Business Media LLC},\n  author = {LeCun, Yann and Bengio, Yoshua and Hinton, Geoffrey},\n  year = {2015},\n  month = may,\n  pages = {436--444},\n}\n"}
```

The entry comes from the registration agency (Crossref, DataCite for arXiv and Zenodo, …) via `https://doi.org/<doi>` with `Accept: application/x-bibtex`, then normalized: one field per line, key as Google Scholar builds it (first author's family name, year, first title word that is not a stop word, ASCII), DOI lowercase, page ranges with `--`, the `url` dropped when it only repeats the DOI.

### `verify_reference`

Arguments: `title`, `authors` (list of names in any common form: `Vaswani`, `Ashish Vaswani`, `Vaswani, Ashish`), `year`, `doi`, and optionally `venue` (journal or proceedings), `pages`, `volume` and `issue`; at least a title or a DOI. Result: `status` `exists` (a record matches), `similar` (a record resembles it, or it is the work but details are cited wrongly; `mismatches` say what differs) or `not_found` (nothing close: invented, or not indexed), `confidence` (0..1), `best_match` (with venue, volume, issue and pages where the record has them) and `mismatches`. Each mismatch names the field, the given value and the record's value, e.g. `pages: given "1123--1134", the record says "4171-4186"`, so the reference can be corrected.

How it decides: with a DOI, the DOI's record (Crossref, then OpenAlex, which also knows DataCite DOIs) is compared with the given title; a DOI of another work or an unregistered DOI is reported and the title is searched instead. Without a DOI, Crossref's bibliographic search (free) runs first, and OpenAlex' title search only if Crossref has no convincing match. OpenAlex joins search words with AND and has no fuzzy matching, so the title search ORs the title's significant words and leaves the tolerance to the comparison: titles are folded (case, accents, punctuation) and compared by edit distance and word overlap, a missing subtitle counts at least 0.9; authors by family name (with a typo allowed for names of five letters or more); years with one year of tolerance (preprint vs. print, also the print and online years Crossref gives). `exists` needs title similarity ≥ 0.9, at least half of the given authors and a year at most one off; `similar` title similarity ≥ 0.75 (or ≥ 0.5 with matching authors). Confidence weighs title 0.7, authors 0.2 and year 0.1 (missing parts are left out of the weighting).

Once a record matches, the details are compared, but only where both the reference and the record have them (data missing in Crossref or OpenAlex is no mismatch): the venue against the record's journal or proceedings title and its other names (Crossref's short title and event, OpenAlex' source and the name as printed), leniently, so that different spellings of the same venue pass (case, punctuation, "Proceedings of the", ordinals, years, abbreviated words such as `Commun. ACM`, an acronym such as `ICML` for "International Conference on Machine Learning" or in parentheses as in `(NAACL-HLT)`; a match if the significant words of one name are all in the other); pages by first and last page (`--`, `–` and abbreviated last pages such as `4171–86` are understood; article numbers are not compared); volume and issue (BibTeX `number`) as numbers; a given DOI against the record's. A wrong venue, pages, volume or issue turns `exists` into `similar`. Preprints are explained rather than flagged: a reference that cites a preprint (arXiv, CoRR, bioRxiv, …) of a work whose published version was found gets a hint to cite the published version; a record that is itself the preprint does not confirm or refute venue and pages; a year one or two years before the published version's is explained as a possible preprint year.

```json
{"title": "Imagenet clasification with deep convolutonal neural netwroks", "authors": ["Krizhevsky"], "year": 2017}
```

```json
{"status": "exists", "confidence": 0.96, "best_match": {"title": "ImageNet classification with deep convolutional neural networks", "authors": ["Alex Krizhevsky", "Ilya Sutskever", "Geoffrey E. Hinton"], "year": 2017, "venue": "Communications of the ACM", "volume": "60", "issue": "6", "pages": "84-90", "type": "journal-article", "doi": "10.1145/3065386", "cited_by": 33522, "url": "https://doi.org/10.1145/3065386", "source": "crossref"}, "mismatches": ["title: spelled slightly differently (similarity 0.94); the record says \"ImageNet classification with deep convolutional neural networks\""]}
```

`{"title": "Language Models are Few-Shot Lerners", "authors": ["Brown", "Mann"], "year": 2020}` (not in Crossref, only in OpenAlex) gives `exists` with confidence 0.98 and the record W3030163527 (DOI 10.48550/arxiv.2005.14165). An invented reference gives `{"status": "not_found", "confidence": 0.4, "note": "No record with a similar title was found in Crossref or OpenAlex. The reference may be invented, or it is not indexed (web pages, software, some books and theses)."}`.

### `check_bib`

`{"bibtex": "<the .bib text>"}`: parses the entries (own parser: braces and parentheses, nested braces, quoted and bare values, `#` concatenation, `@string` macros and month names, `@comment` and `@preamble` skipped, broken entries reported with their line and skipped) and verifies each like `verify_reference` (its DOI if present, an arXiv `eprint` as its DataCite DOI, else title, authors and year; then `journal`/`journaltitle`/`booktitle`, `pages`, `volume` and `number` against the record), four at a time. Per entry: `key`, `status` (`exists`, `similar`, `not_found`, `unverifiable` without title and DOI, `skipped` when the call's time ran out, `error`), `confidence`, `mismatches`, `best_match` (`title`, `year`, `venue`, `volume`, `issue`, `pages`, `doi`) and a `note` (the record's DOI when the entry has none; for `@misc`, `@online`, `@software`, `@techreport` and the like, that `not_found` does not mean invented). Entries that are the same work (same DOI) get a `duplicate:` mismatch. `summary` counts the statuses, `parse_errors` lists broken entries, `not_checked_over_limit` what was beyond `CHECK_BIB_MAX_ENTRIES` (50). All entries of one call share `CHECK_BIB_TIMEOUT` (50 s); the text is limited to 512 KiB.

For example, this entry (BERT appeared at NAACL-HLT 2019, pages 4171–4186)

```bibtex
@inproceedings{devlin2018,
  author    = {Jacob Devlin and Ming-Wei Chang and Kenton Lee and Kristina Toutanova},
  title     = {{BERT}: Pre-training of Deep Bidirectional Transformers for Language Understanding},
  booktitle = {Proceedings of the 35th International Conference on Machine Learning (ICML)},
  year      = {2018},
  pages     = {1123--1134}
}
```

gives

```json
{"key": "devlin2018", "status": "similar", "confidence": 0.97, "mismatches": ["year: given 2018, the record says 2019; if 2018 is the year of a preprint or an online-first version, the published version is from 2019: cite it with 2019 (and its venue and pages) or the preprint as such", "venue: given \"Proceedings of the 35th International Conference on Machine Learning (ICML)\", the record says \"Proceedings of the 2019 Conference of the North American Chapter of the Association for Computational Linguistics: Human Language Technologies, Volume 1 (Long and Short Papers)\"", "pages: given \"1123--1134\", the record says \"4171-4186\""], "best_match": {"title": "BERT: Pre-training of Deep Bidirectional Transformers for Language Understanding", "year": 2019, "venue": "Proceedings of the 2019 Conference of the North American Chapter of the Association for Computational Linguistics: Human Language Technologies, Volume 1 (Long and Short Papers)", "pages": "4171-4186", "doi": "10.18653/v1/n19-1423"}, "note": "The work exists, but the reference's details differ from the record; correct them as the mismatches say."}
```

### `get_citations` and `get_references`

`{"id": "10.48550/arXiv.1706.03762", "limit": 5}` (DOI, OpenAlex ID or arXiv ID; limit 1 to 50, default 10): `work` (the work asked about), `total` (number of citing works, or length of the reference list in OpenAlex) and `results`, most cited first, with three authors each. Citing works come from OpenAlex' `cites:` filter; references from the work's `referenced_works` (the first 100, fetched in one request and sorted by citations).

## Zotero tools (`/mcp/zotero`)

A separate MCP server, so that people without Zotero never see these tools; clients connect both servers. Same bearer tokens, the same rate limit per token (shared with `/mcp`) and the same stateless Streamable HTTP. In addition each request carries the person's Zotero API key in the header `Zotero-API-Key` (or `X-Zotero-API-Key`); the client fills it in per person, e.g. LibreChat's `customUserVars` (see [LibreChat](#librechat)). A person creates the key at <https://www.zotero.org/settings/keys>: "Allow library access" for reading, "Allow write access" only if items should be added, group access for group libraries. Without a key, or with a placeholder the client did not fill in (`{{ZOTERO_API_KEY}}`), every tool answers `No Zotero API key: create one at https://www.zotero.org/settings/keys (…) and enter it in the chat's MCP settings for the Zotero server.` without asking Zotero.

The service asks the [Zotero Web API v3](https://www.zotero.org/support/dev/web_api/v3/basics) (`https://api.zotero.org`, headers `Zotero-API-Key` and `Zotero-API-Version: 3`). `GET /keys/current` says whose key it is and what it may do; that (user ID and permissions, not the key) is remembered for 10 minutes under the key's SHA-256 hash. Only top-level items are listed (no attachments or notes). `library` is empty for the person's own library, or a group's ID or name (only groups the key may read). A `collection` is given by key or by name (case-insensitive; an ambiguous name is an error that lists the candidates with their parents). The citation key of an item is Zotero's own `citationKey` field, else a `Citation Key: …` line in `extra` as Better BibTeX writes it (also the older `bibtex: …`).

- `zotero_search`: `query` (optional; Zotero's quick search over title, creators and year, with `fulltext: true` all fields and the full text), `collection`, `tag`, `item_type` (Zotero item type such as `journalArticle`), `limit` (1 to 50, default 20), `library`. Per item: `key`, `title`, `authors` (at most five, then `et al. (N authors)`), `year`, `item_type`, `venue` (publication, proceedings, book or website title), `volume`, `issue`, `pages`, `doi`, `url`, `citation_key`, `tags`, `collections` (names); plus `total` (Zotero's `Total-Results`).
- `zotero_collections`: `library`; the collections (`key`, `name`, `parent` name, `items` directly in it) and the groups the key can see (`id`, `name`, `items`, `readable`).
- `zotero_bibtex`: `item_keys` (list) or a `collection` (with `include_subcollections`), `format` `bibtex` (default) or `biblatex`, `library`. Items are fetched with `include=data,bibtex` (100 per request, at most 500 per call; `left_out` says how many were not exported), so every entry is tied to its item: `entries` lists `item_key` and `key`. If an item has a citation key, its entry uses it (Zotero's export may build its own keys such as `vaswani_attention_2017`; only the key is replaced, the rest of the entry stays as Zotero wrote it). Also `count`, `missing` (item keys not in the library), `no_export` and `warnings` (entries with emoji or other symbols outside the Basic Multilingual Plane, such as the parrot in the title of "On the Dangers of Stochastic Parrots" as Crossref has it: pdfLaTeX stops at them).
- `zotero_check`: `item_keys` or a `collection` like `zotero_bibtex`; exports them as BibTeX and runs the same check as `check_bib` (at most `CHECK_BIB_MAX_ENTRIES` items, the rest is counted in `not_checked_over_limit`). Same result as `check_bib`, each entry with the Zotero `item_key` in addition, so the item can be corrected in Zotero.
- `zotero_add_by_doi`: `doi` (or an arXiv ID), optionally `collection` (of the person's own library) and `tags`. Not read-only (not destructive, idempotent): needs a key with write access, else it says the key is read-only. It first fetches the work's metadata and searches the library for it: Zotero's quick search does not look into the `DOI` field, so it searches by the title and compares the hits' `DOI` field (or a `DOI:` line in `extra`; for an item without DOI, the folded title and a year at most one off). A work already in the library is not added twice: if a `collection` was given and the item is not in it, the item is put into it (a PATCH of its collections, guarded by its version) and returned as `added_to_collection`, else as `already_in_library`. Otherwise it builds the item from Crossref (with given and family names), or OpenAlex for DOIs Crossref does not know: `journalArticle` (`publicationTitle`, `volume`, `issue`, `pages`), `conferencePaper` (`proceedingsTitle`), `preprint` (`repository`, `archiveID` such as `arXiv:1706.03762`; an arXiv DOI `10.48550/arXiv.<id>` always becomes a preprint in the repository arXiv with the arXiv link, without the venue, volume and pages OpenAlex reports for the published version), `book`, `bookSection` (`bookTitle`), `thesis`, `report` (`institution`), else `document`; with `date` (year), `DOI`, `url`, `abstractNote` and `libraryCatalog` (field names as in Zotero's item templates and [schema](https://api.zotero.org/schema)). It is sent with a fresh `Zotero-Write-Token`, so a retried request does not create a second item. Returns `status` `added`, the new item's `key` and a short summary.

```json
{"query": "attention", "collection": "Thesis"}
```

```json
{"library": "user library", "total": 1, "results": [{"key": "AAAA2345", "title": "Attention Is All You Need", "authors": ["Ashish Vaswani", "Noam Shazeer", "Niki Parmar", "Jakob Uszkoreit", "Llion Jones", "et al. (8 authors)"], "year": 2017, "item_type": "conferencePaper", "venue": "Advances in Neural Information Processing Systems", "volume": "30", "pages": "5998–6008", "url": "https://papers.nips.cc/paper/7181-attention-is-all-you-need", "citation_key": "vaswani2017attention", "tags": ["transformer"], "collections": ["Thesis", "Chapter 2"]}]}
```

Zotero asks clients for at most four concurrent requests and may answer `Backoff: <seconds>` (then no request is sent to Zotero until the time has passed; a request that would have to wait longer than 5 s fails at once with a message) or 429/503 with `Retry-After` (retried like every upstream, see `UPSTREAM_ATTEMPTS`). Zotero requests use an HTTP client of their own without a cache (`ZOTERO_CONCURRENCY`, `ZOTERO_TIMEOUT`).

## Configuration

Environment variables (a `.env` in the working directory is read in development):

| Variable | Default | Meaning |
|---|---|---|
| `MCP_TOKENS` | — (required) | Accepted bearer tokens, comma-separated, each `name=token` or a bare token (named `client<n>`), at least 24 characters. The name appears in logs and limits, the token nowhere. One per client: `litellm=…,librechat=…,dp-claude-code=…` |
| `CONTACT_EMAIL` | — (required) | A functional contact address of the operators (e.g. a team mailbox), **never a person's**: it is sent to every API in the User-Agent `dhbw-literature-mcp/<version> (mailto:<CONTACT_EMAIL>)` and as `mailto` to OpenAlex and Crossref (their "polite pool"; Crossref contacts this address if the service misbehaves) |
| `OPENALEX_API_KEY` | empty | OpenAlex API key (strongly recommended, see below); sent as `Authorization: Bearer`, never in a URL |
| `SEMANTIC_SCHOLAR_API_KEY` | empty | Semantic Scholar key (`x-api-key`); without it the shared anonymous limit often answers 429 |
| `ENABLE_ARXIV` / `ENABLE_SEMANTIC_SCHOLAR` | `true` / `true` | Offer these sources in `search_literature` |
| `ENABLE_ZOTERO` | `true` | Serve the Zotero tools on `/mcp/zotero` |
| `ZOTERO_CONCURRENCY` / `ZOTERO_TIMEOUT` | `4` / `30s` | Requests to the Zotero API in flight at once (Zotero asks for at most 4), time limit of one Zotero request (an export of 100 items with BibTeX can take a while) |
| `LISTEN_ADDR` | `:8080` | `/mcp`, `/mcp/zotero`, `/healthz`, `/metrics` |
| `RATE_LIMIT_PER_MINUTE` / `RATE_LIMIT_BURST` | `120` / `30` | Requests to `/mcp` and `/mcp/zotero` together per token (token bucket); `0` = no limit. Behind LiteLLM or LibreChat all people share one token, so this is a limit for the whole platform, not per person |
| `UPSTREAM_TIMEOUT` | `15s` | Time limit of one request to an API |
| `UPSTREAM_CONCURRENCY` | `8` | Requests to the APIs in flight at once (all tools, all clients) |
| `UPSTREAM_ATTEMPTS` | `3` | Tries per request; 429, 5xx and network errors are retried with exponential backoff (500 ms doubling, jitter), honoring `Retry-After` up to 5 s; a longer `Retry-After` (a spent daily budget) fails at once |
| `CACHE_SIZE` / `CACHE_TTL` | `10000` / `24h` | In-memory LRU cache of answers of the public APIs (200 and 404) per URL; `0` disables. Zotero answers are never cached |
| `CHECK_BIB_MAX_ENTRIES` / `CHECK_BIB_TIMEOUT` / `CHECK_BIB_CONCURRENCY` | `50` / `50s` / `4` | Limits of one `check_bib` call |
| `DEV_MODE` | `false` | Console logging at debug level |

arXiv is asked at most once every 3 s and Semantic Scholar once a second (their terms); concurrent searches wait.

**OpenAlex costs.** Since 2026 OpenAlex meters its API: single works by ID or DOI are free, a search (`search`, `search.title`) costs $0.001, a filter list (citations, references) $0.0001. Without a key all callers from one IP share $0.10 a day (about 100 searches); a free key gives $1 a day (about 1000 searches) for this service, more needs prepaid usage or a plan. `verify_reference` and `check_bib` ask Crossref (free) first and OpenAlex only when Crossref has no convincing match; the cache keeps every answer for a day. `/metrics` shows the remaining budget (`literature_mcp_openalex_budget_remaining_usd`), and when it is spent `search_literature` falls back to Crossref.

**Privacy.** Queries, titles and BibTeX are never logged at info level: a tool call logs only its name, outcome and duration (`tool call`), errors with details only at debug level, and upstream errors never contain the URL. What leaves the service are the search terms and references themselves, sent to the public APIs above.

**Zotero keys and libraries.** A person's Zotero API key exists in the service only for the duration of one request: it comes in the request header, goes to `api.zotero.org` and nowhere else, and is never stored, logged (not even at debug level), put into an error message, a metric label or a tool result; what the key may access is remembered for 10 minutes under its SHA-256 hash, never the key itself. Library contents are personal data: Zotero answers bypass the shared cache (requests are marked no-cache and go through a client that has no cache), so one person's answers can never be served to another (a test runs two keys against a shared cache to show it). Queries and library contents are not logged at info level, like everything else. Zotero calls show up in the metrics only as `upstream="zotero"`.

## Endpoints and metrics

- `POST /mcp`: MCP Streamable HTTP, stateless (no `Mcp-Session-Id`, JSON responses, `GET`/`DELETE` answer 405); `Authorization: Bearer <token>` required (401 otherwise, 429 with `Retry-After` over the limit); requests up to 1 MiB.
- `POST /mcp/zotero`: the Zotero tools, the same way (same tokens and limit), plus the header `Zotero-API-Key` (or `X-Zotero-API-Key`) per request.
- `GET /healthz`: `ok`.
- `GET /metrics` (no token; keep it off the Ingress): `literature_mcp_tool_calls_total{tool,outcome}`, `literature_mcp_tool_duration_seconds{tool}`, `literature_mcp_upstream_requests_total{upstream,outcome}` (`ok`, `not_found`, `rate_limited`, `server_error`, `client_error`, `network_error`), `literature_mcp_upstream_retries_total{upstream}`, `literature_mcp_upstream_duration_seconds{upstream}`, `literature_mcp_cache_requests_total{upstream,result="hit|miss"}`, `literature_mcp_rejected_requests_total{reason="unauthorized|rate_limited"}`, `literature_mcp_openalex_budget_remaining_usd`. No queries or tokens in any label.

## Deployment

Image `ghcr.io/pfisterer/literature-mcp:<VERSION>` (CI on `main`, or `make publish`), non-root (65532), read-only root file system possible, nothing written at runtime. One replica is enough and intended: cache and rate limits are per process.

`deploy/k8s/` holds plain manifests for a small k3s with Traefik and cert-manager (Namespace, ConfigMap, Deployment, Service, Ingress exposing only `/mcp` and `/mcp/zotero`):

```bash
kubectl create namespace literature-mcp
kubectl -n literature-mcp create secret generic literature-mcp \
  --from-literal=MCP_TOKENS="litellm=$(openssl rand -hex 32),librechat=$(openssl rand -hex 32)" \
  --from-literal=OPENALEX_API_KEY=<key>
# set host and ClusterIssuer in deploy/k8s/ingress.yaml, CONTACT_EMAIL in deploy/k8s/configmap.yaml
kubectl apply -k deploy/k8s
```

### LiteLLM MCP gateway

In LiteLLM's `config.yaml` (the token from the Secret as an environment variable of the LiteLLM pod; `os.environ/` is resolved by LiteLLM; `authentication_token` is also accepted as `auth_value`):

```yaml
mcp_servers:
  literature:
    url: https://literature-mcp.example.org/mcp   # or http://literature-mcp.literature-mcp.svc.cluster.local/mcp in the same cluster
    transport: http
    auth_type: bearer_token
    authentication_token: os.environ/LITERATURE_MCP_TOKEN
    description: "Literature search (OpenAlex, arXiv, Semantic Scholar), BibTeX for DOIs, verification of references and .bib files"
    allow_all_keys: true   # or restrict with access_groups
```

Clients of the gateway then see the tools under LiteLLM's MCP endpoint (`/mcp`, with their LiteLLM key), prefixed with the server name.

### LibreChat

In `librechat.yaml`, for all users, with the token as `LITERATURE_MCP_TOKEN` in LibreChat's environment (`${…}` is substituted by LibreChat):

```yaml
mcpServers:
  literature:
    type: streamable-http
    title: "Literatur"
    description: "Literatursuche, BibTeX zu DOIs, Prüfung von Quellen und .bib-Dateien"
    url: https://literature-mcp.example.org/mcp
    headers:
      Authorization: "Bearer ${LITERATURE_MCP_TOKEN}"
    startup: true
    chatMenu: true
    timeout: 70000   # check_bib may take up to CHECK_BIB_TIMEOUT
```

The Zotero server needs each person's own key, so it uses `customUserVars` (LibreChat v0.8.x): each person enters the key once when connecting (or later under "Configure" in the chat composer or in the MCP settings), LibreChat stores it per user and server and puts it in place of `{{ZOTERO_API_KEY}}` in the header at runtime. `startup: false` because there is no key at LibreChat's start; servers with `customUserVars` are connected per user anyway. `requiresOAuth: false` because the server is protected by a static `Authorization` header; `serverInstructions: true` passes the server's instructions to the model (LibreChat's default is none).

```yaml
mcpServers:
  zotero:
    type: streamable-http
    title: "Zotero"
    description: "Eigene Zotero-Bibliothek durchsuchen, BibTeX exportieren, Quellen prüfen und per DOI hinzufügen"
    url: https://literature-mcp.example.org/mcp/zotero
    headers:
      Authorization: "Bearer ${LITERATURE_MCP_TOKEN}"
      Zotero-API-Key: "{{ZOTERO_API_KEY}}"
    customUserVars:
      ZOTERO_API_KEY:
        title: "Zotero-API-Schlüssel"
        description: "Unter https://www.zotero.org/settings/keys anlegen (Bibliothek lesen; Schreiben nur, wenn Quellen hinzugefügt werden sollen)"
    startup: false
    requiresOAuth: false
    serverInstructions: true
    chatMenu: true
    timeout: 60000
```

### Claude Code and Codex

For a person's own use, give them their own token (`name=token` in `MCP_TOKENS`) so the limit and the logs are theirs:

```bash
claude mcp add --transport http literature https://literature-mcp.example.org/mcp --header "Authorization: Bearer $LITERATURE_MCP_TOKEN"
```

Codex (`~/.codex/config.toml`):

```toml
[mcp_servers.literature]
url = "https://literature-mcp.example.org/mcp"
bearer_token_env_var = "LITERATURE_MCP_TOKEN"
```

## Development

`make build`, `make test`, `make vet`, `make vuln` (govulncheck), `make docker-build`, `make publish` (from a clean tree, refuses an already published version). Go 1.27.5, [official MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) v1.9.1.

Tests run offline against recorded answers of the real APIs in `testdata/upstream/<api>/<hash>.http` (first line status and request, then the body; public metadata), served by `internal/testutil`. A test that asks something new fails with the missing file's name; `make record` (`RECORD=1`) fetches missing answers once from the real APIs (429 and 5xx are not recorded), delete a file to record it again. The Semantic Scholar fixture is hand-written in the documented format because the anonymous API answered 429 while recording. The Zotero fixtures (`testdata/upstream/zotero`) are hand-written too, after the examples and field names of the Web API documentation and Zotero's schema, because a personal library needs a personal key; they use two made-up keys (one that may write, one read-only) and are never recorded. A fixture may give response headers after the status line as lines starting with `> ` (`> Total-Results: 4`); for Zotero the file name's hash also covers the method (if not GET) and the `Zotero-API-Key` header, since the answer depends on the key. The MCP tests (`internal/server`) connect the SDK's client over Streamable HTTP to the real handler, token and limits included.

Layout: `cmd/` (main), `internal/config`, `internal/server` (HTTP, tokens, limits), `internal/tools` (MCP tools, `zotero.go` for the Zotero server), `internal/zotero` (Zotero Web API client, items, export), `internal/verify` (reference check, `check_bib`), `internal/sources` (OpenAlex, Crossref, doi.org, arXiv, Semantic Scholar), `internal/upstream` (HTTP client: cache, retries, pacing, concurrency), `internal/bibtex` (parser, LaTeX to text, citation keys), `internal/textmatch` (folding, similarity), `internal/cache` (LRU with TTL), `internal/metrics`.
