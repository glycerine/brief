# Brief on Goardex 1.0.0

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

## Verification

- `go test ./... -count=1 -timeout=30m -json` passed. The test log has 704 passing top-level tests and 1,459 passing subtests. Eight top-level tests were skipped by their normal environment gates (corpus, compression, comparison and OpenSearch Dashboards tests). The existing `mpp_keyword` subtest also skipped. The ingestion test ran separately with its corpus enabled.
- `go vet ./...` passed. A focused race run covered Goardex generations and failed batches, exact aggregation and scan equivalence, pinned searches and concurrent shard close. A separate run with `-tags synctest` covered the DST, Tube conformance, Tube table and synctest tests.
- Engine-specific tests were ported, including dynamic dates, direct term checks, stored values, the optional memory harness and segment-size inspection. No test needed to be removed. New tests exercise partial and full compaction, updates, deletes, long field names, old readers after merge, disk reopen and rejection of a failed batch.
- In a separate migration smoke test, the original commit created a five-operation disk shard and truncated its log to start at sequence 5. The converted build rebuilt it from YogaDB, checked the surviving and deleted terms, and checked them again after reopening the Goardex files.
