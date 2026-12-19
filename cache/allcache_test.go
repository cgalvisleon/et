package cache

import (
	"fmt"
	"testing"
	"time"
)

// TestAllCachePages checks that AllCache returns the keys sorted, cuts the requested
// page and treats page < 1 as 1 and rows < 1 as 30.
func TestAllCachePages(t *testing.T) {
	if IsLoad() {
		t.Skip("the cache is already loaded")
	}
	local = newMemStore()
	t.Cleanup(Close)

	for _, i := range []int{4, 1, 35, 3, 2} {
		local.set(fmt.Sprintf("k:%02d", i), "v", time.Hour)
	}
	for i := range 40 {
		local.set(fmt.Sprintf("z:%02d", i), "v", time.Hour)
	}

	keysOf := func(page, rows int) ([]string, int, int, int) {
		t.Helper()
		list, err := AllCache("k:*", page, rows)
		if err != nil {
			t.Fatalf("AllCache(%d, %d): %v", page, rows, err)
		}
		result := []string{}
		for _, item := range list.Result {
			result = append(result, item.Str("key"))
		}
		return result, list.All, list.Page, list.Rows
	}

	got, all, _, _ := keysOf(1, 10)
	want := []string{"k:01", "k:02", "k:03", "k:04", "k:35"}
	if fmt.Sprint(got) != fmt.Sprint(want) || all != 5 {
		t.Fatalf("page 1 = %v (all %d); want %v (all 5)", got, all, want)
	}

	if got, _, _, _ = keysOf(2, 2); fmt.Sprint(got) != fmt.Sprint([]string{"k:03", "k:04"}) {
		t.Fatalf("page 2 of 2 = %v; want [k:03 k:04]", got)
	}

	if got, _, _, _ = keysOf(4, 2); len(got) != 0 {
		t.Fatalf("page past the end = %v; want none", got)
	}

	got, _, page, _ := keysOf(0, 2)
	if page != 1 || fmt.Sprint(got) != fmt.Sprint([]string{"k:01", "k:02"}) {
		t.Fatalf("page 0 = %v (page %d); want [k:01 k:02] (page 1)", got, page)
	}

	list, err := AllCache("z:*", 1, 0)
	if err != nil {
		t.Fatalf("AllCache rows 0: %v", err)
	}
	if list.Rows != 30 || len(list.Result) != 30 || list.All != 40 {
		t.Fatalf("rows 0 = %d results (rows %d, all %d); want 30 (rows 30, all 40)", len(list.Result), list.Rows, list.All)
	}
	if list.Result[0].Str("key") != "z:00" || list.Result[29].Str("key") != "z:29" {
		t.Fatalf("rows 0 cut %s…%s; want z:00…z:29", list.Result[0].Str("key"), list.Result[29].Str("key"))
	}
}
