//go:build bench

package search

import "os"

// NZBLNK_PARALLEL_GROUPS=1 turns on FindRequest.ParallelGroups for the benchmarks.
func init() { parallelGroups = os.Getenv("NZBLNK_PARALLEL_GROUPS") == "1" }
