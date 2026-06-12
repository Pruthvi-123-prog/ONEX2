package auth_test

import (
	"strings"
	"testing"

	"github.com/jinzhu/gorm"
	"github.com/stretchr/testify/require"
)

func openSQLiteTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	db, err := gorm.Open("sqlite3", ":memory:")
	if err != nil && strings.Contains(err.Error(), "requires cgo") {
		t.Skip("sqlite test requires a cgo-enabled sqlite3 driver")
	}
	require.NoError(t, err)
	return db
}
