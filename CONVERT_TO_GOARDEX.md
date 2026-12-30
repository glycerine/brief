# Brief on Goardex 1.0.0

## Concurrent search throughput

**Goardex and Bleve delivered similar throughput at 16 and 32 clients.**
On four shards of the file corpus, 16 clients sustained 256 searches/s
with Goardex and 255 with Bleve. Doubling the clients to 32 added only
about 6% throughput while nearly doubling average response time on both
engines. For this workload, **16 concurrent searches per node** is a
good starting point when response time matters.

These are complete HTTP searches. Higher **QPS** means more searches
completed per second. Lower latency means a faster response to each
client. The latency columns show **Bleve → Goardex** in milliseconds.
The p50 is the median and p95 shows the slow end of the distribution.

### Mixed file searches across four shards, 20,869 files

| Clients | Bleve QPS | Goardex QPS | QPS change | Mean ms | p50 ms | p95 ms |
|---:|---:|---:|---:|---:|---:|---:|
| 1 | 63.5 | 61.6 | -3.0% | 15.74 → 16.23 | 11.73 → 11.96 | 39.88 → 34.84 |
| 4 | 170.6 | 164.1 | -3.8% | 23.41 → 24.34 | 12.18 → 11.66 | 58.37 → 61.81 |
| 16 | 254.6 | 255.9 | +0.5% | 62.22 → 62.25 | 14.93 → 15.50 | 214.43 → 232.63 |
| 32 | 271.9 | 270.5 | -0.5% | 116.11 → 117.21 | 28.03 → 30.06 | 427.88 → 415.77 |
| 64 | 296.4 | 271.1 | -8.5% | 212.60 → 231.14 | 61.96 → 56.17 | 787.42 → 826.55 |

At 64 clients, the three short runs spanned 250–304 QPS for Bleve
and 233–272 QPS for Goardex. The median request finished sooner on
Goardex, but its average and p95 were higher. For users waiting on
slower searches, p95 rose above three quarters of a second on both
engines.

#### Longer check at 64 clients

Because the three-second results varied most at 64 clients, I repeated
the file mix with two independent 15-second windows per engine. Each
process went directly to 64 clients after warm-up. The rows are in run
order.

| Engine | Searches | QPS | Mean ms | p50 ms | p95 ms |
|---|---:|---:|---:|---:|---:|
| Goardex | 4,820 | 316.7 | 201.31 | 49.93 | 742.46 |
| Bleve | 3,997 | 261.2 | 243.50 | 44.42 | 994.85 |
| Bleve | 4,183 | 275.7 | 231.60 | 51.36 | 993.25 |
| Goardex | 4,384 | 285.4 | 224.00 | 47.73 | 977.41 |

Goardex handled more searches per second in both longer runs, reversing
the short-window result. The duration and prior load differed between
the two experiments, so **neither engine has a clear, repeatable
throughput advantage at 64 clients**. On both engines p95 approached
one second in at least one longer run.

### Repeated filtered search on one shard, 5,000 documents

| Clients | Bleve QPS | Goardex QPS | QPS change | Mean ms | p50 ms | p95 ms |
|---:|---:|---:|---:|---:|---:|---:|
| 1 | 189.0 | 185.7 | -1.8% | 5.29 → 5.39 | 5.22 → 5.30 | 5.65 → 6.21 |
| 4 | 858.6 | 872.1 | +1.6% | 4.66 → 4.58 | 4.41 → 4.25 | 7.30 → 6.96 |
| 16 | 1,358.2 | 1,344.6 | -1.0% | 11.77 → 11.89 | 11.66 → 11.86 | 14.88 → 15.11 |
| 32 | 1,070.9 | 1,087.9 | +1.6% | 29.83 → 29.35 | 29.79 → 29.30 | 34.87 → 34.52 |
| 64 | 931.3 | 920.1 | -1.2% | 68.43 → 69.21 | 68.72 → 69.35 | 78.86 → 79.28 |

Both engines peaked at 16 clients among the levels tested. At 64 clients,
throughput dropped by about a third from that peak and mean latency rose
from about 12 ms to 69 ms. Switching engines changed throughput by less
than 2% at every level on this query. The earlier single-request shard
timings below isolate just the internal search phase and do not predict
the capacity of the HTTP service under concurrent load.

### How the search measurements were taken

The client and one in-memory Brief node ran on the same 48-thread host.
Each client sent one HTTP POST to `/bench/_search` at a time over loopback,
starting the next immediately after consuming and checking the previous
reply. The clock includes HTTP, query compilation, shard work, merging,
returning the ten best hits with sources, and client-side JSON validation.
The client requested exact hit counts. These results describe a warmed,
read-only node. They exclude indexing, inter-node RPC and WAN latency.

- **Filtered search** repeats the earlier scored `fox river` match with a
  `tag=b` filter over the same seeded 5,000 documents on one shard. It
  matches 918 documents.
- **File search** uses four shards and the 20,869 files in
  `test_vectors/corpus.tar.gz`. Fixed IDs keep shard placement stable.
  Requests cycle globally through eight scored body matches. The six
  two-word searches use the default OR operator. The two broader terms
  occur frequently in the archive's generated text.

| Body match | shard index | search query | cluster node | request error | context time | file data | eap | bgf |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| Hits | 298 | 202 | 334 | 561 | 500 | 415 | 3,380 | 3,354 |

Each run waited for every shard to finish indexing, warmed each query,
then warmed one request per client before each timed window. Clients
started together, issued requests for three seconds and finished any
outstanding requests. QPS divides completed searches by wall time
including that final drain. Latencies were recorded per request. Each
entry in the client-count tables is the median of three independent runs
of that metric.
A p95 of 100 ms means 95% of requests finished within 100 ms in the
corresponding run. The percentiles for the file mix combine narrow and
broad queries. Short runs make small differences uncertain.

To reproduce, copy `search_throughput_test.go` unchanged into a clean
checkout of Bleve baseline `926ec97` and use the same file with Goardex
`6bd54e8`. Run the command below in each repository root, one process
at a time. The order here was Bleve, Goardex, Goardex, Bleve, Bleve,
Goardex. Each process runs both workloads in ascending client counts.

```sh
BRIEF_SEARCH_WINDOW=3s go test . -run '^TestSearchThroughput$' -v -count=1 -timeout=5m
BRIEF_SEARCH_WINDOW=15s go test . -run '^TestSearchThroughput$/^files$/^clients_64$' -v -count=1 -timeout=5m
```

## Indexing and aggregation summary

**Goardex cut in-memory indexing time by 62% and indexed dashboard latency
by 47%.** The result changed on the bundled file corpus. Search visibility
took 6–10% longer and the index alone used 3.3–3.4 times as much disk.
For a file-search deployment, the disk cost is the main drawback of this
implementation.

## Shard benchmarks

| Workload | Bleve ms/op | Goardex ms/op | Time change | Bytes/op, before → after | Allocations/op, before → after |
|---|---:|---:|---:|---:|---:|
| ShardCommit | 21.510 | 19.214 | -10.7% | 1,309,666 → 368,250 | 4,050 → 1,863 |
| ShardCommit3 | 40.440 | 32.508 | -19.6% | 4,228,369 → 1,477,262 | 11,622 → 5,588 |
| DashboardAggs/index | 21.999 | 11.566 | -47.4% | 8,269,923 → 6,456,874 | 51,504 → 47,630 |
| DashboardAggs/documents | 173.010 | 177.953 | +2.9% | 41,346,557 → 41,106,978 | 937,423 → 924,294 |
| ShardSearch/index | 2.372 | 2.527 | +6.6% | 734,346 → 744,703 | 11,007 → 9,933 |
| ShardSearch/fullscan | 48.599 | 53.631 | +10.4% | 19,007,918 → 19,031,492 | 282,851 → 282,858 |
| Index5000 | 554.634 | 210.460 | -62.1% | 255,663,168 → 189,815,389 | 2,346,483 → 682,464 |

The largest gains came from building the in-memory index and running
the dashboard directly from the index. The dashboard that decoded source
documents saw little change. Scored query latency rose by 0.156 ms despite
fewer allocations. The full-scan control also slowed by 10.4%, so these
samples alone cannot isolate the cause of the smaller scored-search change.

To check the scored-search result, I ran four more pairs of fresh test
processes using the same benchmark with `-benchtime=1s`, alternating
which engine went first. Bleve took 2.322, 2.294, 2.352 and 2.385 ms.
Goardex took 2.600, 2.526, 2.598 and 2.609 ms. The medians were 2.337
and 2.599 ms, respectively. **Goardex took 11.2% longer in this check**
and was slower in every pair.

## Disk ingestion on 20,869 files

Both engines indexed the same archive, about 63.3 MB of JSON sources.
Bulk time ends when all writes have been acknowledged. Searchable time
includes the wait for an indexed query to find every document. The whole
shard includes YogaDB.

| Storage mode | Measure | Bleve | Goardex | Change |
|---|---|---:|---:|---:|
| Copied in | Bulk time (s) | 2.197 | 2.275 | +3.6% |
| Copied in | Searchable time (s) | 5.831 | 6.418 | +10.1% |
| Copied in | Index (MB) | 29.54 | 100.67 | +240.8% |
| Copied in | Whole shard (MB) | 73.75 | 145.00 | +96.6% |
| By path | Bulk time (s) | 1.427 | 1.446 | +1.3% |
| By path | Searchable time (s) | 5.497 | 5.822 | +5.9% |
| By path | Index (MB) | 29.98 | 99.78 | +232.8% |
| By path | Whole shard (MB) | 50.24 | 120.07 | +139.0% |

Copy-in time to visibility ranged from 5.738 to 5.912 s with Bleve and
6.326 to 6.568 s with Goardex. By path the ranges were 5.457–5.522 s and
5.701–5.952 s. The difference between modes shrank once the measurement
included indexing.

Brief stores term strings in both the keyword dictionary and the per-document
vector used for scoring and phrases. That duplication is a candidate for
optimization. These measurements do not isolate its share of the cost.
The Goardex adapter also holds segment bytes in memory, including older
generations retained by live point-in-time readers. Bytes/op measures
allocation traffic, not peak or retained memory.

## What changed

This branch uses Goardex v1.0.0 and Goaring v1.0.0 for the shard index.
YogaDB still holds the original documents and operation log. The CLI now
imports this repository, since the copy of Brief in rpc_hybrid still used
Bleve. The standalone go-porterstemmer library remains part of Brief's
English analyzer. Neither the CLI nor the library links the Bleve index,
Scorch or Zap.

The [migration guide](https://goaring.com/goardex/how-to/from-bleve/)
describes Goardex's declared fields and immutable indexes. Brief needs
dynamic field paths, mapping changes that apply only to future writes and
in-memory replicas. Each batch therefore uses a Goardex builder with its
own schema. The shard publishes an immutable view of the segments, masks
superseded ids and periodically combines batches of comparable sizes.
Merges use column values so older documents retain their original analysis.
Point-in-time readers keep their original bytes and visibility masks.

Brief continues to implement OpenSearch query semantics and BM25 scoring.
It indexes distinct analyzed terms in Goardex keyword fields for exact
postings and dictionary expansion. Goardex numeric columns answer ranges.
Search uses Goardex Matches and reuses a [Goaring bitmap](https://goaring.com/goaring/how-to/)
across segments. Stored columns supply text frequencies, lengths, positions
and ordered doc values. Phrase checks on arrays and text over 1 MiB use
the source. Analyzed terms over Goardex's 65,535-byte limit cause source
evaluation for that field. This measures the complete Brief integration,
including its own scoring and aggregation work.

## Existing shards

A replica writes `goardex/manifest` and immutable `.gdx` files alongside
`docs.yoga`. The manifest records the indexed sequence and the schema of
each referenced file. The writer syncs the new segment before publishing
the manifest by rename. Opening a shard verifies the referenced segments.
A missing index starts at zero, replaying the log or rebuilding from
documents if the log has been truncated. Keep files indexed by reference
available during this rebuild. Budget space for both generations during
migration. The new code never opens, writes or automatically deletes an
old `bleve/` directory.

## Measurement method

Baseline commit `926ec979d2a243cd5ee68b9179c71c05ced04484` used
`github.com/glycerine/bleve/v2 v2.6.4-jea-10`. Both builds ran on the
same Linux amd64 host with Go 1.27.5 and an AMD Ryzen Threadripper 3960X
(24 cores, Go benchmark suffix 48). The tables show medians of three samples.
A negative time change means faster. Small differences can reflect run
variation. The 500 ms runs give few iterations for the slower workloads.

The original first dashboard sample included asynchronous indexing.
Both measured versions wait for the final checkpoint before starting the
query benchmarks. A separate benchmark times indexing on a fresh shard.
The corpus test measures through a verified filtered count. Brief's
`_refresh` returns immediately and an unfiltered count reads YogaDB
directly. A bool filter around match_all forces a read of the indexed view.

For a repeatable baseline, extract the
commit into a separate directory and copy this branch's
`es_ixview_bench_test.go`, `es_exact_bench_test.go` and
`ingest_speed_test.go` into it. The engine label in those copied tests
will say goardex even when the baseline implementation is Bleve.

```sh
go test . -run '^$' -bench 'Benchmark(ES_|ShardCommit)' -benchmem -benchtime=500ms -count=3
BRIEF_COMPARE_INGEST=test_vectors/corpus.tar.gz go test . -run '^TestIngestSpeed$' -v -count=3 -timeout=10m
```

- **Index5000** writes 50 batches of 100 deterministic documents into a fresh in-memory shard, waits for indexing and closes it. Source generation is outside the timer.
- **ShardSearch** scores a two-term body match with a tag filter over 5,000 documents. The full scan is a control.
- **DashboardAggs** filters 20,000 documents by date and tags, then calculates a histogram, averages, terms, statistics and cardinality. The documents variant reads matching sources with a cold cache.
- **ShardCommit** times ten-document YogaDB commits on disk while indexing runs asynchronously. ShardCommit3 runs three independent shards concurrently. Neither measures time to search visibility.
- **TestIngestSpeed** sends 106 prebuilt bulk requests with four in flight to a one-node disk cluster. Both copy-in and by-path runs check that all 20,869 documents in the bundled archive are searchable. Disk sizes count allocated bytes after settling and close, in decimal MB.

## Search benchmark verification

All 116,917 timed searches passed across the six sweeps and four longer
runs. Every response returned ten hits, the expected number of successful
shards and the same total as its warm-up query. The logged totals agreed
across both engines. The benchmark checks counts, not ranked hit identities.

## Conversion verification before the throughput benchmark

- `go test ./... -count=1 -timeout=30m -json` passed. The test log has 704 passing top-level tests and 1,459 passing subtests. Eight top-level tests were skipped by their normal environment gates (corpus, compression, comparison and OpenSearch Dashboards tests). The existing `mpp_keyword` subtest also skipped. The ingestion test ran separately with its corpus enabled.
- `go vet ./...` passed. A focused race run covered Goardex generations and failed batches, exact aggregation and scan equivalence, pinned searches and concurrent shard close. A separate run with `-tags synctest` covered the DST, Tube conformance, Tube table and synctest tests.
- Engine-specific tests were ported, including dynamic dates, direct term checks, stored values, the optional memory harness and segment-size inspection. No test needed to be removed. New tests exercise partial and full compaction, updates, deletes, long field names, old readers after merge, disk reopen and rejection of a failed batch.
- In a separate migration smoke test, the original commit created a five-operation disk shard and truncated its log to start at sequence 5. The converted build rebuilt it from YogaDB, checked the surviving and deleted terms, and checked them again after reopening the Goardex files.
