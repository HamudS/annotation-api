<p align="center">
  <img src="assets/banner.svg" alt="annotation-api. Know how far your annotators agree, and notice when one of them stops." width="100%">
</p>

People label data over weeks, not in one sitting. `annotation-api` collects those labels as they are made and answers three questions at any moment:

- **How far do we agree?** Krippendorff's alpha for the team, Cohen's kappa for each pair.
- **Which items need a second look?** The most disputed come first.
- **Whose work has changed?** Each annotator's last week is compared with their own month before.

It is one small Go program and a Postgres database, with a dashboard built in.

<p align="center">
  <img src="assets/drift.svg" alt="Daily agreement of five invented annotators over five weeks. ben fell from 87% to 51% in the last 7 days and is marked as drifting. The other four are steady." width="100%">
</p>
<p align="center"><sub>Drawn from the sample data below. The annotators and their labels are invented.</sub></p>

## Try it

You need Docker.

```bash
export ADMIN_KEY=$(openssl rand -hex 24)
docker compose up --build -d
docker compose run --rm api demo
```

The last command loads five weeks of invented labels and prints a project name and key. Open <http://localhost:8080> and sign in with them.

## Use the API

Create a project with the admin key. The response holds the project's own key, which is shown only once.

```bash
curl localhost:8080/v1/projects \
  -H "Authorization: Bearer $ADMIN_KEY" \
  --json '{"name": "sentiment"}'
```

```bash
export KEY=ak_...   # the key from the response
```

Send labels as people make them:

```bash
curl localhost:8080/v1/projects/sentiment/labels \
  -H "Authorization: Bearer $KEY" \
  --json '{"labels": [
    {"item": "s01", "annotator": "amina", "label": "positive"},
    {"item": "s01", "annotator": "ben",   "label": "neutral"}
  ]}'
```

Or send a whole CSV file. This one is a small made-up set of Arabic, Amharic and English reviews:

```bash
curl localhost:8080/v1/projects/sentiment/labels \
  -H "Authorization: Bearer $KEY" -H "Content-Type: text/csv" \
  --data-binary @examples/sentiment.csv
```

Then ask what needs a second look:

```bash
curl "localhost:8080/v1/projects/sentiment/review?limit=1" -H "Authorization: Bearer $KEY"
```

```json
{
  "items": [
    {
      "item": "s05",
      "labels": {"amina": "neutral", "ben": "positive", "sara": "negative"},
      "agreement": 0,
      "majority": null
    }
  ],
  "threshold": 0.67,
  "total": 5
}
```

And who is drifting. This is one entry from the sample data:

```json
{
  "annotator": "ben",
  "status": "drifting",
  "baseline": {"items": 391, "agreement": 0.873},
  "recent": {"items": 97, "agreement": 0.510},
  "change": -0.363
}
```

### Endpoints

| | Path under `/v1/projects` | What it does |
| --- | --- | --- |
| `POST` | `/{project}/labels` | Add labels, as JSON or CSV |
| `GET` | `/{project}/report` | Alpha, agreement by annotator, kappa by pair, confused labels |
| `GET` | `/{project}/review` | Items below the threshold, most disputed first |
| `GET` | `/{project}/drift` | Each annotator's recent work against their own past |
| `GET` | `/{project}/history` | Agreement by day or week |
| `GET` | `/{project}/items/{item}` | One item, with every change made to it |
| `DELETE` | `/{project}/items/{item}/labels/{annotator}` | Withdraw a label |
| `GET` `POST` | `/` | List or create projects (admin key) |
| `POST` | `/{project}/key` | Replace a project's key (admin key) |
| `DELETE` | `/{project}` | Delete a project and its labels (admin key) |

The running service describes every parameter and response at `/openapi.yaml`.

## Nothing is overwritten

A corrected label is stored beside the old one, and the latest counts. So any result can be read as it stood on an earlier date:

```bash
curl "localhost:8080/v1/projects/sentiment/report?as_of=2026-12-01T00:00:00Z" \
  -H "Authorization: Bearer $KEY"
```

It also makes retries safe: sending the same batch twice changes nothing.

## How drift is decided

An annotator is marked as drifting when all of these hold:

1. They have at least 20 scored items in the last 7 days, and 20 in the 28 days before.
2. Their agreement with the others fell by at least 10 points.
3. The fall is larger than chance would easily explain (2.58 standard errors).

One person's mistakes pull everyone's score down a little. So the service marks the largest fall first, sets that person's labels aside, and measures the rest again.

The windows and limits can be changed on each request. When only two people share items, their scores fall together, and the service marks both because it cannot tell which one changed.

A drop is a reason to talk, not a verdict. The guideline may have changed, or the items may have become harder.

## Reading alpha

Alpha is 1 for perfect agreement and 0 for what chance would give. By Krippendorff's rule of thumb, 0.8 and above is reliable, and 0.667 to 0.8 supports only tentative conclusions.

The scores match those of [labelcheck](https://github.com/HamudS/labelcheck), a command line tool that checks one file at a time. The tests compare the two on the same data. Use labelcheck for a file you already have, and this service while the work is still going on.

## Settings

| Variable | |
| --- | --- |
| `DATABASE_URL` | Postgres connection string. Required, version 15 or newer. |
| `ADMIN_KEY` | At least 16 characters. Required to serve. |
| `ADDR` | Address to listen on. Default `:8080`. |

Tables are created on first start. To run without Docker, with Go 1.27 and your own Postgres:

```bash
DATABASE_URL=postgres://localhost/annotation ADMIN_KEY=choose-a-long-secret go run ./cmd/annotation-api
```

## Good to know

- It serves plain HTTP and has no rate limits, so put a proxy with HTTPS in front before exposing it.
- Results are computed from all of a project's labels on each request. Nothing is cached.
- Items are flagged by exact matches, also for ratings, where a 4 and a 5 count as different. Alpha does take the distance into account at the `ordinal` and `interval` levels.
- It finds disputed items but does not record a final answer for them.

## Develop

```bash
docker run -d --name annotation-test -p 5433:5432 -e POSTGRES_PASSWORD=test postgres:17-alpine
TEST_DATABASE_URL="postgres://postgres:test@localhost:5433/postgres?sslmode=disable" go test -race ./...
```

Without `TEST_DATABASE_URL`, the tests that need a database are skipped. Every API response in the tests is checked against the OpenAPI file.

```
cmd/annotation-api    starts the service
internal/agreement    the scores, drift and history, with no database or HTTP
internal/store        Postgres
internal/api          HTTP, the OpenAPI file and the dashboard
internal/demo         the sample data
```

## License

MIT
