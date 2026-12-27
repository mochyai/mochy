package sql

import (
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestMigrationParity(t *testing.T) {
	t.Parallel()
	matrix.CheckMigrationParity(t, []store.Migrations{Migrations()})
}
