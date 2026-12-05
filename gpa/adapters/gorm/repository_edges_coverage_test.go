package gpagorm

import (
	"testing"

	"lemmego.org/gpa"
)

func TestGormHavingValidationAndNamedRepositoryFactory(t *testing.T) {
	provider, cleanup := setupTestProvider(t)
	defer cleanup()
	repo := NewRepository[TestUser](provider.db, provider)

	valid := repo.applyHaving(provider.db.Model(&TestUser{}), gpa.WhereCondition("age", gpa.OpGreaterThan, 20))
	if valid.Error != nil {
		t.Fatalf("valid HAVING condition: %v", valid.Error)
	}
	invalid := repo.applyHaving(provider.db.Model(&TestUser{}), gpa.WhereCondition("age; DROP TABLE users", gpa.OpEqual, 1))
	if invalid.Error == nil {
		t.Fatal("unsafe HAVING field was accepted")
	}
	unchanged := repo.applyHaving(provider.db.Model(&TestUser{}), gpa.CompositeCondition{
		Logic: gpa.LogicAnd,
		Conditions: []gpa.Condition{
			gpa.WhereCondition("age", gpa.OpGreaterThan, 20),
			gpa.WhereCondition("age", gpa.OpLessThan, 60),
		},
	})
	if unchanged.Error != nil {
		t.Fatalf("composite HAVING condition should remain unchanged: %v", unchanged.Error)
	}

	gpa.Registry().Register("coverage-gorm", provider)
	t.Cleanup(func() { gpa.Registry().Unregister("coverage-gorm", provider) })
	gpa.Registry().RegisterDefault(provider)
	t.Cleanup(func() { gpa.Registry().Unregister("default", provider) })
	if named := GetRepositoryByName[TestUser]("coverage-gorm"); named == nil {
		t.Fatal("named repository factory returned nil")
	}
	if defaultNamed := GetRepositoryByName[TestUser](); defaultNamed == nil {
		t.Fatal("default repository factory returned nil")
	}
}

func TestInstanceNameRejectsMoreThanOneName(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("multiple instance names were accepted")
		}
	}()
	instanceNameToSource("one", "two")
}
