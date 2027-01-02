# Thumbnail quality and performance

On 2 January 2027, all 16 JPEGs matched the baseline byte for byte. The largest change was in memory allocated per set of four thumbnails from a 6.3 MP JPEG. It fell from 94.13 MB to 18.89 MB. The maintained fork [expands subsampled JPEG rows on demand](https://github.com/schankst/resize/blob/v1.1.0/CHANGELOG.md).

## Results

The baseline was [Olsen at 70ab2d8](https://github.com/adewale/olsen/commit/70ab2d869a5b426df66c56855dd71da29c0a7731), using nfnt/resize at 83c6a99. The updated build uses schankst/resize v1.1.0. Both use Lanczos3 and the same JPEG settings.

| Decoded input | Before, ms | After, ms | Change | Before, MB | After, MB | Allocations before → after |
|---|---:|---:|---:|---:|---:|---:|
| JPEG 1200×800 | 122.6 | 147.1 | +20.0% | 22.17 | 10.74 | 199.5 → 222 |
| JPEG 3072×2048 | 619.0 | 387.6 | −37.4% | 94.13 | 18.89 | 194.5 → 219 |
| RGBA 3200×2400 | 552.0 | 411.9 | −25.4% | 23.66 | 23.66 | 177 → 177 |
| Gray 1440×2160 | 226.9 | 203.8 | −10.2% | 5.24 | 5.24 | 170 → 169.5 |

Each row is the median of six runs with `GOMAXPROCS=4`. Each run timed four calls to the indexer's `GenerateThumbnailsWithDiag` on a decoded image. Each call generates 64, 256, 512 and 1024 pixel JPEGs at qualities 80, 85, 90 and 92. Timing includes resizing and JPEG encoding. It excludes source decoding, quality scoring, metadata, hashing and database writes. MB measures total heap allocation per call in decimal megabytes. The JPEG path makes more individual allocations while allocating fewer bytes overall.

Wall times varied on the shared runner. For example, the smaller JPEG took 91–193 ms before and 69–293 ms after. The larger JPEG improved in all six paired runs. Treat these measurements as workload-specific observations, especially for RGBA and Gray, whose allocation totals barely moved.

A second set of six pairs pinned to one CPU produced the following medians. The direction of the small JPEG timing changed. There is no consistent speed result for that case. The JPEG allocation savings held under both configurations.

| Input | Before, ms | After, ms | Change | Before, MB | After, MB |
|---|---:|---:|---:|---:|---:|
| JPEG 1200×800 | 186.1 | 172.6 | −7.3% | 22.16 | 10.65 |
| JPEG 3072×2048 | 705.0 | 636.1 | −9.8% | 94.13 | 18.69 |
| RGBA 3200×2400 | 823.0 | 797.3 | −3.1% | 23.66 | 23.66 |
| Gray 1440×2160 | 316.8 | 307.9 | −2.8% | 5.24 | 5.24 |

## Quality

The benchmark decodes each delivered JPEG and compares it with a separate Catmull-Rom resize from the same original using `golang.org/x/image/draw`. The scores below are the unweighted means across four sizes, using Olsen's global luminance SSIM and RGB PSNR in dB. Both revisions produced the same scores, byte counts and per-size SHA-256 digests.

| Source | SSIM, both | PSNR, both | Total JPEG bytes, both |
|---|---:|---:|---:|
| JPEG 1200×800 | 0.9169 | 35.65 | 178,079 |
| JPEG 3072×2048 | 0.9952 | 27.04 | 462,215 |
| RGBA 3200×2400 | 0.9973 | 28.10 | 512,942 |
| Gray 1440×2160 | 0.9805 | 27.74 | 390,875 |

The small JPEG is the repository fixture `testdata/photos/test2.jpg`. The larger JPEG and RGBA use deterministic gradients, fine checks and diagonal edges. The portrait grayscale input combines ramps and checks. These synthetic inputs exercise resampling and chroma subsampling. They cover a limited range of content.

## Reproduce

Use Go 1.26.12 on Linux/amd64 with CGO. The original runner used an AMD EPYC 9V74. Run this from the updated checkout. It imports the same benchmark into a temporary archive of the baseline, keeping the working tree unchanged.

```bash
set -eu
bench=$(mktemp -d)
git archive 70ab2d8 go.mod go.sum internal pkg testdata/photos | tar -x -C "$bench"
cp internal/quality/thumbnail_benchmark_test.go "$bench/internal/quality/"
(cd "$bench" && go test -c -o "$bench/before.test" ./internal/quality)
go test -c -o "$bench/after.test" ./internal/quality
cd "$bench/internal/quality"
for i in 1 2 3 4 5 6; do
    order="before after"
    if [ $((i%2)) = 0 ]; then order="after before"; fi
    for rev in $order; do
        "$bench/$rev.test" -test.v -test.run '^$' -test.bench '^BenchmarkThumbnailPipeline$' \
            -test.cpu=4 -test.benchtime=4x -test.benchmem > "$bench/$rev-$i.log"
        grep 'ns/op' "$bench/$rev-$i.log"
        grep 'JPEG SHA-256' "$bench/$rev-$i.log" > "$bench/$rev-$i.hashes"
    done
    diff -u "$bench/before-$i.hashes" "$bench/after-$i.hashes"
done
```

The paired runs alternate execution order. For the single-CPU check, replace `-test.cpu=4` with `-test.cpu=1` and prefix the binary invocation with `taskset -c 3` or another available CPU.
