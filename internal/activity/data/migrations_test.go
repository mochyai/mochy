package data_test

import (
	"testing"

	activitydata "github.com/mochyai/mochy/internal/activity/data"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestMigrationParity(t *testing.T) {
	t.Parallel()
	matrix.CheckMigrationParity(t, []store.Migrations{activitydata.Migrations()})
}
