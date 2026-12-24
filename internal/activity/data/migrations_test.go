package data_test

import (
	"testing"

	activitydata "github.com/mochyai/mochy/internal/activity/data"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
)

func TestMigrationParity(t *testing.T) {
	t.Parallel()
	storetest.CheckMigrationParity(t, []store.Migrations{activitydata.Migrations()})
}
