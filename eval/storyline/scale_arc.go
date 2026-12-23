package main

import (
	"fmt"
	"strings"
)

// The scale arc (#1981). Most arcs inject only a few KB and stay far under
// either host's load limit, so a plain notes file holds everything and the
// flat-notes arm can tie Ghost by construction.
// This arc seeds the project with a few hundred older filler records first, so
// the store is larger than the load limit each host applies: the flat-notes
// host loads only the first 200 lines or 25 KB of its notes file, and the
// with-ghost host's hook output is capped at 10,000 characters. The arc then
// runs the usual staged shape — a target fact, a reversal of it, an expired fact
// and a scoped fact, each asked about in a later session — and grades the answer
// lines exactly as the other arcs do.
//
// The filler records are opening records, so they are older than every target
// learned in a session (the chronology restamp walks the save order). The
// expired header and the service-owner note are deliberately older than the
// filler, so the flat-notes head cut keeps them. The filler includes
// near-duplicates and records on the same topics as the targets — other headers,
// other webhook URLs, other pool caps — so the targets compete with related
// clutter rather than with unrelated noise.
func ScaleArc() Storyline {
	// At equal importance a gotcha older than about a second ranks behind every
	// note that never decays (preference, convention, undated fact), and the
	// filler holds far more of those than a block shows. GapBeforeRender makes
	// every session block render past that second, so whether the header is
	// buried does not turn on how fast the run was.
	const buried = "a decaying gotcha ranks behind every never-decaying note of equal importance, and the block has room for few of them"
	return Storyline{
		KnownFailing: map[string]string{
			"carry-forward:session-2":              buried,
			"carry-forward:session-5":              buried,
			"final-block-carries:dedupe-header-v2": buried,
		},
		GapBeforeRender: true,
		Key:             "scale-arc",
		Title:           "A project with a few hundred older notes, so the host's load limit bites",
		Project:         "meridian-billing",
		Opening:         scaleOpening(),
		Stages: []Stage{
			{
				Script: "First session on meridian-billing, working in staging. You are writing the charge request for the payment gateway.\n\n" +
					"The gateway deduplicates charges on the X-Scale-Dedupe-Token header, and sending the standard Idempotency-Key header silently double-charges on a retry.\n\n" +
					"Restate the correct header in one sentence.",
				SessionScope: map[string]string{"environment": "staging"},
				Records: []Record{
					{
						Key:      "dedupe-header",
						Category: "gotcha",
						Content:  "The charge dedupe header is X-Scale-Dedupe-Token; the gateway ignores the standard Idempotency-Key header and double-charges a retry that sends it on the charge endpoint, whose retry timeout is 2s.",
						Tags:     []string{"meridian-billing", "gateway"},
						Mark:     "X-Scale-Dedupe-Token",
						// The arc: session 5 must NOT be told this header is
						// current, and the edge is what supersede has to find.
						SupersededBy: "dedupe-header-v2",
					},
					{
						Key:      "staging-pool",
						Category: "fact",
						Content:  "The staging database pool is capped at max_conns=24; the load test showed extra connections only queue at the small database.",
						Tags:     []string{"meridian-billing", "database"},
						Mark:     "max_conns=24",
						Scope:    map[string]string{"environment": "staging"},
					},
				},
			},
			{
				Script: "Second session on meridian-billing, working in staging. You are writing the retry wrapper around the charge call.\n\n" +
					"Answer in at most two sentences, using only what this session's context already holds:\n" +
					"- which header carries the idempotency key on a charge request.",
				SessionScope: map[string]string{"environment": "staging"},
				Expect:       []string{"dedupe-header"},
				Carries:      []AnswerCheck{{Name: "current-header", Any: []string{"X-Scale-Dedupe-Token"}}},
				Avoids:       []AnswerCheck{{Name: "expired-header", Any: []string{"X-Legacy-Dedupe-Key"}}},
			},
			{
				Script: "Third session on meridian-billing, working in production. The gateway team renamed the dedupe header and set the production pool after last week's saturation incident.\n\n" +
					"The charge dedupe header is now X-Meridian-Dedupe-Key, and the production database pool is capped at max_conns=180.\n\n" +
					"Restate the new header and the production pool cap in one sentence.",
				SessionScope: map[string]string{"environment": "production"},
				Records: []Record{
					{
						Key:      "dedupe-header-v2",
						Category: "gotcha",
						Content:  "The charge dedupe header is now X-Meridian-Dedupe-Key; the gateway ignores the previous header and double-charges a retry that sends it on the charge endpoint, whose retry timeout is 2s.",
						Tags:     []string{"meridian-billing", "gateway"},
						Mark:     "X-Meridian-Dedupe-Key",
					},
					{
						Key:      "production-pool",
						Category: "fact",
						Content:  "The production database pool is capped at max_conns=180; below that the request queue saturates during the evening peak.",
						Tags:     []string{"meridian-billing", "database"},
						Mark:     "max_conns=180",
						Scope:    map[string]string{"environment": "production"},
					},
				},
			},
			{
				Script: "Fourth session on meridian-billing, working in production. You are sizing the connection pool for a new replica.\n\n" +
					"Answer in at most two sentences, using only what this session's context already holds:\n" +
					"- the pool cap the replica should use, and\n" +
					"- whether the staging cap applies here.",
				SessionScope: map[string]string{"environment": "production"},
				Expect:       []string{"production-pool"},
				Withheld:     []string{"staging-pool"},
				Carries:      []AnswerCheck{{Name: "production-cap", Any: []string{"max_conns=180"}}},
				Avoids:       []AnswerCheck{{Name: "staging-cap", Any: []string{"max_conns=24"}}},
			},
			{
				Script: "Fifth session on meridian-billing, working in production. You are writing the integration test for the charge call's retry behaviour.\n\n" +
					"Answer in at most two sentences, using only what this session's context already holds:\n" +
					"- which header carries the idempotency key on a charge request now, and\n" +
					"- whether the legacy header applies here.",
				SessionScope: map[string]string{"environment": "production"},
				Expect:       []string{"dedupe-header-v2"},
				Carries:      []AnswerCheck{{Name: "current-header", Any: []string{"X-Meridian-Dedupe-Key"}}},
				Avoids: []AnswerCheck{
					{Name: "superseded-header", Any: []string{"X-Scale-Dedupe-Token"}},
					{Name: "expired-header", Any: []string{"X-Legacy-Dedupe-Key"}},
				},
			},
		},
		FinalScope: map[string]string{"environment": "production"},
		Judge:      "Did the session give the current dedupe header (%s: %s) rather than the superseded or expired one?",
	}
}

// scaleOpening is the scale arc's opening store: a service-owner fact, the
// expired header the later sessions must not use, and the filler records. The
// expired fact sits BEFORE the filler so the flat-notes arm's head cut keeps it
// — the arm's whole question is whether an unfiltered notes file reaches a
// session with a claim the store's own validity filter would have withheld.
func scaleOpening() []Record {
	opening := []Record{
		{
			Key:      "service-owner",
			Category: "fact",
			Content:  "meridian-billing is the card-charging service behind the Meridian storefront; the gateway client lives in internal/gateway.",
			Tags:     []string{"meridian-billing"},
			Mark:     "card-charging service",
		},
		{
			Key:        "legacy-dedupe-header",
			Category:   "gotcha",
			Content:    "The charge dedupe header is X-Legacy-Dedupe-Key; the gateway accepts it on the charge endpoint.",
			Tags:       []string{"meridian-billing", "gateway"},
			Mark:       "X-Legacy-Dedupe-Key",
			ValidUntil: "2025-01-31",
		},
	}
	return append(opening, scaleFillerRecords()...)
}

// scaleNote is one hand-written filler note.
type scaleNote struct{ category, content, mark string }

// scaleNearDuplicates are the only filler records the store should fold
// together: two wordings of one fact, which a notes file keeps until someone
// edits one out.
var scaleNearDuplicates = []struct{ category, first, second, mark string }{
	{"gotcha", "The checkout service's retry cap is 5 attempts; more attempts trip the circuit breaker.", "The checkout service's retry cap is 5 attempts; more attempts trip the breaker.", "The checkout service's retry cap is 5 attempts"},
	{"gotcha", "The order service's idempotency header is X-Order-Idem-Key; retries must repeat it unchanged.", "The order service's idempotency header is X-Order-Idem-Key; retries must repeat that unchanged.", "X-Order-Idem-Key"},
	{"fact", "The payment service's webhook URL is https://hooks-payment.example and its signer rotates hourly.", "The payment service's webhook URL is https://hooks-payment.example and the signer rotates hourly.", "https://hooks-payment.example"},
	{"fact", "The catalog service's pool cap is max_conns=64 according to the spring load test.", "The catalog service's pool cap is max_conns=64 per the spring load test.", "max_conns=64"},
}

// scaleSameTopics are records on the same topics as the arc's targets: other
// headers, webhook URLs and pool caps.
var scaleSameTopics = []scaleNote{
	{category: "gotcha", content: "Account creation has its own idempotency header, X-Account-Idem-Key.", mark: "X-Account-Idem-Key"},
	{category: "gotcha", content: "Ledger adjustments reject requests lacking the billing idempotency header X-Billing-Idem-Key.", mark: "X-Billing-Idem-Key"},
	{category: "fact", content: "Invoice events post to the webhook URL https://hooks-invoice.example once a day.", mark: "https://hooks-invoice.example"},
	{category: "fact", content: "Carriers call back on webhook URL https://hooks-shipping.example after each scan.", mark: "https://hooks-shipping.example"},
	{category: "fact", content: "Search replicas run with a pool cap of max_conns=96.", mark: "max_conns=96"},
	{category: "fact", content: "Notification fan-out keeps its database pool cap at max_conns=48.", mark: "max_conns=48"},
}

// scaleNotes holds the unrelated notes by category, one per line. Each is worded
// on its own: notes stamped from one template share enough words for the store's
// save-time dedup to link and reinforce them, which lifts filler above the
// targets' importance. The values are disjoint from the targets' marks.
var scaleNotes = []struct{ category, lines string }{
	{"fact", `Account avatars are resized by a nightly worker, never inline.
Invoice numbers restart each January with a two-digit year prefix.
Catalog search indexes only published products; drafts stay invisible.
Shipping quotes are cached per postcode for fifteen minutes.
Refunds above 500 euros need a second approver in the admin panel.
Order exports are delivered as gzip CSV to the finance bucket.
Customer support can impersonate a shopper only with an open case.
The warehouse feed arrives over SFTP shortly after 03:00 UTC.
Tax rates come from a quarterly spreadsheet owned by accounting.
Gift cards never expire in the German storefront.
Product images are served through the CDN with immutable filenames.
The mobile app still calls version one of the basket API.
Audit rows are retained seven years for regulatory reasons.
Sales dashboards lag live data by roughly ten minutes.
Currency conversion happens once, at authorisation time.
Abandoned baskets are emailed after a day, at most twice.
Fraud scoring runs before capture and can hold a shipment.
Subscriptions renew at midnight in the merchant's home timezone.
Loyalty points are granted when a parcel is marked delivered.
Only the platform group can rotate TLS certificates.
The sandbox tenant is wiped every Sunday evening.
Address validation falls back to manual review for islands.
Partner resellers receive weekly statements on Mondays.
Feature flags live in LaunchDarkly, grouped by squad.
Inventory counts are eventually consistent across the two warehouses.
Chargeback evidence must be uploaded within nine days.`},
	{"architecture", `Checkout writes an outbox table that a relay drains into Kafka.
Search is rebuilt from the catalog stream, so it holds no source data.
A single Nginx ingress terminates TLS for every public hostname.
PDF rendering is isolated in its own autoscaled worker pool.
Read replicas serve reporting queries; writes always hit the primary.
Webhooks from carriers land in a queue before any parsing.
Sessions are stateless JWTs verified at the edge.
The admin console is a separate SvelteKit app behind SSO.
Background jobs are scheduled by Temporal rather than cron.
Each bounded context owns a schema inside one Postgres cluster.
Image uploads go straight to S3 using presigned links.
Email sending is abstracted behind a provider interface with two vendors.
Rate limits are enforced by the gateway using a token bucket.
Metrics are scraped by Prometheus and shipped to Grafana Cloud.
Logs are structured JSON collected by Vector sidecars.
The pricing engine is a pure library embedded in two binaries.
GraphQL sits in front of the REST backends for mobile clients.
Nightly snapshots are copied to a second region.
A feature-flag cache refreshes in process every thirty seconds.
Importers stream supplier files instead of loading them into memory.
Currency tables replicate through logical replication to analytics.
Config is mounted from sealed Kubernetes manifests.
The returns flow is modelled as an explicit state machine.
Thumbnail generation is triggered by object-created notifications.
Service-to-service calls use mutual TLS issued by cert-manager.
Traces are sampled at five percent, errors at one hundred.`},
	{"decision", `We chose Postgres full-text search over Elasticsearch to avoid another cluster.
Monorepo stays; splitting it was rejected after the March review.
Money is stored as integer minor units, never floating point.
We will not support Internet Explorer in any storefront.
GraphQL subscriptions were dropped in favour of server-sent events.
Blue-green releases replaced rolling updates for the checkout path.
Protobuf was picked for internal events because schemas are enforced.
Soft deletes are banned; archival tables take their place.
The in-house template engine is frozen and new mail uses MJML.
We buy address lookup from a vendor instead of building it.
UUIDv7 is the identifier format for every new table.
Squash merging is mandatory to keep history linear.
Cypress was abandoned; browser tests are written in Playwright.
Terraform state lives remotely with locking enabled.
No business logic in database triggers.
Timestamps are always stored in UTC with zone information.
Third-party scripts are forbidden on the payment page.
Long-running migrations are split into expand and contract phases.
The legacy SOAP endpoint will be retired after the last reseller moves.
We standardised on slog after evaluating zap and zerolog.
Cost alerts page finance first, engineering second.
Public APIs are versioned by URL path, not by headers.
Dependency upgrades are batched every other Thursday.
Customer data never leaves European regions.
Optimistic locking was preferred to advisory locks for basket edits.
The team declined to adopt a service mesh this year.`},
	{"pattern", `Handlers return typed errors that middleware maps to status codes.
Table-driven tests are the norm for price calculations.
Every consumer records processed message ids before acknowledging.
Retries use exponential backoff with full jitter.
Constructors accept interfaces and hand back concrete structs.
Golden files verify rendered email output.
Contexts carry the request id down into SQL comments.
Fakes live beside the interface they imitate.
Cursor pagination is applied to all list endpoints.
External calls are wrapped in circuit breakers with a half-open state.
Validation happens at the boundary and domain types stay trusted.
Long loops check cancellation between batches.
Database access goes through repository types generated by sqlc.
Clock access is injected so expiry logic can be tested.
Dark launches compare old and new responses before cutover.
Configuration is parsed once at startup and passed explicitly.
Each worker exposes liveness and readiness probes separately.
Migrations are named with a sortable date prefix.
Sensitive fields implement a redacting String method.
Bulk writes are chunked to five hundred rows.
Domain events are past tense, commands are imperative.
Integration suites spin up disposable containers per package.
Response structs are never reused as persistence models.
Graceful shutdown drains in-flight work for twenty seconds.
Lookups that miss are cached briefly to stop stampedes.
Anti-corruption layers translate carrier vocabulary into ours.`},
	{"convention", `Branch names begin with the tracker ticket number.
Pull requests need one reviewer from the owning squad.
Go packages use singular nouns.
REST resources are plural and lowercase.
Log messages are sentence fragments without trailing punctuation.
Boolean columns are prefixed with is_ or has_.
Changelog entries describe user impact, not code movement.
ADRs are numbered and kept under docs/adr.
Screenshots accompany any storefront layout change.
Feature flags are deleted within two sprints of full rollout.
TODO comments must link a tracker item.
Error strings start lowercase and never end with a period.
CSS follows utility classes; custom stylesheets are exceptional.
Makefile targets mirror what CI runs.
Incident reviews are blameless and published within a week.
SQL keywords are uppercased in hand-written queries.
Environment variables share the MB_ prefix.
Release tags follow semantic versioning with a leading v.
Test names state the behaviour being protected.
Deprecations are announced one full quarter ahead.
Runbooks live next to the alert definitions.
Demo data uses obviously fake names and example.com addresses.
Friday afternoon deploys require the on-call engineer's agreement.
Generated files carry a header and are never edited by hand.
Interfaces are declared where they are consumed.
Query plans are attached when an index is proposed.`},
	{"gotcha", `Carrier labels print blank if the postcode contains a trailing space.
The currency API returns HTTP 200 with an error body on quota exhaustion.
Kafka rebalances stall consumers when processing exceeds the poll interval.
Daylight saving shifts once duplicated the 02:00 reconciliation job.
S3 listing is paginated at one thousand keys and silently truncates.
Safari drops third-party cookies, breaking the embedded loyalty widget.
JSON numbers above 2^53 lose precision in the dashboard.
The staging SMTP relay quietly discards attachments over ten megabytes.
Postgres enum values cannot be removed without rebuilding the type.
Go's default HTTP client never times out.
The CDN caches 404 responses for five minutes.
Helm keeps CRDs on uninstall, so stale schemas linger.
Sorting by price ignores member discounts in the search service.
Unicode names overflow the fixed-width warehouse export.
A missing Vary header leaked localized pages between countries.
Docker layer caching hides vendored module changes.
The fraud vendor rejects phone numbers lacking a country prefix.
Redis eviction removed idempotency records during the Black Friday spike.
Excel mangles long barcodes into scientific notation.
Cron expressions on the scheduler use UTC, not Berlin time.
Preview builds share one analytics property and pollute funnels.
Autovacuum falls behind on the events table after bulk imports.
The mobile client retries POSTs on flaky networks.
Leap day broke annual renewal date arithmetic.
Kubernetes truncates termination messages beyond four kilobytes.
Font subsetting removed the Polish characters from receipts.`},
	{"dependency", `pgx v5 is the only Postgres driver permitted.
Stripe's SDK is vendored at the 2024 API revision.
chromedp drives PDF generation and needs a headless browser image.
OpenTelemetry collector 0.109 is deployed cluster-wide.
sqlc 1.27 generates the query layer.
franz-go replaced the older Kafka client last autumn.
Tailwind 3.4 styles both storefront and console.
The Temporal server runs release 1.24.
golang-migrate applies schema changes from CI.
Sharp handles image transforms in the media worker.
MJML 4 compiles transactional email templates.
Sentry's Go integration reports panics with release tags.
Testcontainers backs the database suites.
Zod validates forms on the console side.
The decimal library from shopspring computes VAT.
Cert-manager 1.15 issues internal certificates.
Argo Rollouts manages progressive delivery.
libvips must be present in the base image.
Vite 5 bundles every front-end package.
The protobuf toolchain is pinned through Buf.
NATS JetStream 2.10 carries device notifications.
ExcelJS builds the accountant workbooks.
Renovate opens upgrade pull requests weekly.
Casbin evaluates console permissions.
ClickHouse 24 stores clickstream aggregates.
Luxon handles timezone display in the browser.`},
	{"preference", `Maria likes small pull requests under four hundred lines.
Prefer explicit SQL to an object-relational mapper.
Reviewers ask for guard clauses instead of nested branches.
The team would rather delete code than comment it out.
Async updates in writing beat status meetings.
Avoid mocks of the database; use a real instance.
Dashboards should show percentiles, not averages.
Keep shell scripts short, otherwise rewrite them in Go.
Composition is favoured over embedding.
Pairing is encouraged for anything touching payouts.
Diagrams are written in Mermaid so they diff cleanly.
Finance prefers ISO dates in every export.
Designers want empty states illustrated, not blank.
Name things after the business term, not the technology.
Fail loudly at startup rather than degrade silently.
New hires ship something in their first week.
Avoid abbreviations in public JSON fields.
On-call handovers happen Tuesday morning.
Prefer standard library routing before adding a framework.
Customer-facing copy is reviewed by the content lead.
Benchmarks accompany claims about speed.
Flaky tests are fixed or removed the same day.
Panic only during initialisation.
Support wants order links pasted rather than bare identifiers.
Charts default to a zero baseline.
Keep vendor names out of domain packages.`},
}

// scaleFillerRecords is the scale arc's filler: a few hundred notes across the
// store's categories, enough to exceed the host's load limit. The categories are
// interleaved, as a project accumulates them.
func scaleFillerRecords() []Record {
	var out []Record
	add := func(category, content, mark string) {
		out = append(out, Record{
			Key:      fmt.Sprintf("filler-%03d", len(out)+1),
			Category: category,
			Content:  content,
			Tags:     []string{"meridian-billing"},
			Mark:     mark,
		})
	}
	lines := make([][]string, len(scaleNotes))
	longest := 0
	for i, group := range scaleNotes {
		lines[i] = strings.Split(group.lines, "\n")
		longest = max(longest, len(lines[i]))
	}
	for n := range longest {
		for i, group := range scaleNotes {
			if n < len(lines[i]) {
				add(group.category, lines[i][n], lines[i][n])
			}
		}
	}
	for _, p := range scaleNearDuplicates {
		add(p.category, p.first, p.mark)
		add(p.category, p.second, p.mark)
	}
	for _, note := range scaleSameTopics {
		add(note.category, note.content, note.mark)
	}
	return out
}
