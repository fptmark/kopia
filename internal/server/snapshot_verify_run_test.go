package server

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/taskstore"
)

func TestVerifyDescriptionShowsASampleAsAWholePercent(t *testing.T) {
	require.Equal(t, "2% of files", describeVerifyMode(taskstore.VerifyModeSample, 2.427924735444617))
	require.Equal(t, "1% of files", describeVerifyMode(taskstore.VerifyModeSample, 0.2), "never 0%")
	require.Equal(t, "5% of files", describeVerifyMode(taskstore.VerifyModeSample, 5))
}
