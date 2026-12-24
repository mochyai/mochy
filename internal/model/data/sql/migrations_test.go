package sql

import (
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
)

func TestMigrationParity(t *testing.T) {
	t.Parallel()
	storetest.CheckMigrationParity(t, []store.Migrations{Migrations()})
}
