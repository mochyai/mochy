package egress_test

import (
	"os"
	"testing"

	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestMain(m *testing.M) { os.Exit(matrix.Main(m)) }
