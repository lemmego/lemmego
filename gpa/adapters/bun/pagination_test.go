package gpabun

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"lemmego.org/gpa"
)

// Limit and Offset page through FindAll's results. bun v1.3 changed both to
// take int64, and gpa keeps them as int, so this pins the conversion: a page
// in the middle of the result set is exactly the rows it should be.
func TestFindAllPagesWithLimitAndOffset(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	defer cleanup()
	ctx := context.Background()
	for age := 1; age <= 5; age++ {
		user := &TestUser{Name: fmt.Sprintf("user %d", age), Email: fmt.Sprintf("u%d@example.test", age), Age: age}
		if err := repo.Create(ctx, user); err != nil {
			t.Fatal(err)
		}
	}

	page, err := repo.FindAll(ctx, gpa.OrderBy("age", gpa.OrderAsc), gpa.Limit(2), gpa.Offset(2))
	if err != nil {
		t.Fatalf("FindAll: %v", err)
	}
	var ages []int
	for _, user := range page {
		ages = append(ages, user.Age)
	}
	if !reflect.DeepEqual(ages, []int{3, 4}) {
		t.Fatalf("the second page of two holds ages %v, want [3 4]", ages)
	}
}
