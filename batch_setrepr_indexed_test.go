package pebble

import (
	"bytes"
	"testing"

	"github.com/cockroachdb/pebble/vfs"
	"github.com/stretchr/testify/require"
)

// TestBatchSetReprIndexed verifies that calling SetRepr on an indexed batch
// rebuilds the point, range-deletion, and range-key indexes and discards stale
// offsets/caches from any prior contents.
func TestBatchSetReprIndexed(t *testing.T) {
	d, err := Open("", &Options{FS: vfs.NewMem()})
	require.NoError(t, err)
	defer func() { require.NoError(t, d.Close()) }()

	require.NoError(t, d.Set([]byte("db-key"), []byte("db-val"), Sync))
	require.NoError(t, d.Set([]byte("r/1"), []byte("v1"), Sync))
	require.NoError(t, d.Set([]byte("r/2"), []byte("v2"), Sync))

	// Build a source batch with point keys, a range deletion, and a range key.
	src := d.NewBatch()
	defer src.Close()
	require.NoError(t, src.Set([]byte("k1"), []byte("val1"), nil))
	require.NoError(t, src.DeleteRange([]byte("r/1"), []byte("r/3"), nil))
	require.NoError(t, src.RangeKeySet([]byte("rk/a"), []byte("rk/z"), []byte("s1"), []byte("rkv"), nil))

	t.Run("fresh-indexed-batch", func(t *testing.T) {
		b := d.NewIndexedBatch()
		defer b.Close()

		require.NoError(t, b.SetRepr(bytes.Clone(src.Repr())))

		// Point key must be visible via Get.
		v, closer, err := b.Get([]byte("k1"))
		require.NoError(t, err)
		require.Equal(t, []byte("val1"), v)
		require.NoError(t, closer.Close())

		// Range deletion must mask underlying DB keys.
		_, _, err = b.Get([]byte("r/1"))
		require.ErrorIs(t, err, ErrNotFound)

		// Range key must be visible via a PointsAndRanges iterator.
		it, err := b.NewIter(&IterOptions{KeyTypes: IterKeyTypePointsAndRanges})
		require.NoError(t, err)
		defer func() { require.NoError(t, it.Close()) }()
		require.True(t, it.SeekGE([]byte("rk/a")))
		rks := it.RangeKeys()
		require.Len(t, rks, 1)
		require.Equal(t, []byte("rkv"), rks[0].Value)
	})

	t.Run("overwrite-nonempty-indexed-batch-shorter-repr", func(t *testing.T) {
		b := d.NewIndexedBatch()
		defer b.Close()

		// Populate b with a much larger payload and materialize range caches.
		longKey := bytes.Repeat([]byte("old-key-"), 16)
		longVal := bytes.Repeat([]byte("old-val-"), 64)
		require.NoError(t, b.Set(longKey, longVal, nil))
		require.NoError(t, b.DeleteRange([]byte("db-"), []byte("db~"), nil))
		require.NoError(t, b.RangeKeySet([]byte("old/a"), []byte("old/z"), []byte("s0"), []byte("old-rk"), nil))
		// Populate cached tombstones / rangeKeys.
		_, _, err := b.Get([]byte("db-key"))
		require.ErrorIs(t, err, ErrNotFound)

		// Replace b's representation with a much shorter batch.
		shortSrc := d.NewBatch()
		defer shortSrc.Close()
		require.NoError(t, shortSrc.Set([]byte("a"), []byte("1"), nil))

		require.NoError(t, b.SetRepr(bytes.Clone(shortSrc.Repr())))

		// Must not panic with out-of-bounds offsets from the old buffer,
		// must see the new key, and must NOT retain the old DeleteRange.
		v, closer, err := b.Get([]byte("a"))
		require.NoError(t, err)
		require.Equal(t, []byte("1"), v)
		require.NoError(t, closer.Close())

		v, closer, err = b.Get([]byte("db-key"))
		require.NoError(t, err)
		require.Equal(t, []byte("db-val"), v)
		require.NoError(t, closer.Close())

		_, _, err = b.Get(longKey)
		require.ErrorIs(t, err, ErrNotFound)
	})
}
