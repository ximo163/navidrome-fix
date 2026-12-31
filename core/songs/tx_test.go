package songs

import (
	"errors"
	"time"

	"github.com/mattn/go-sqlite3"
	"github.com/navidrome/navidrome/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// busyDS refuses the first transactions, as SQLite does while a scan writes.
type busyDS struct {
	model.DataStore
	refusals int
}

func (d *busyDS) WithTx(block func(tx model.DataStore) error, _ ...string) error {
	if d.refusals > 0 {
		d.refusals--
		return sqlite3.Error{Code: sqlite3.ErrBusy}
	}
	return block(d)
}

var _ = Describe("withTx", func() {
	runs := 0
	run := func(refusals int, result error) error {
		runs = 0
		s := &service{ds: &busyDS{refusals: refusals}}
		return s.withTx(GinkgoT().Context(), "test", func(model.DataStore) error {
			runs++
			return result
		})
	}

	It("tries again while the database is busy", func() {
		Expect(run(2, nil)).To(Succeed())
		Expect(runs).To(Equal(1))
	})

	It("does not repeat other errors", func() {
		boom := errors.New("boom")
		Expect(run(0, boom)).To(MatchError(boom))
		Expect(runs).To(Equal(1))
	})

	It("asks the user to try later when the database stays busy", func() {
		DeferCleanup(func(d time.Duration) { busyTimeout = d }, busyTimeout)
		busyTimeout = 0
		Expect(run(1000, nil)).To(MatchError(ErrScanning))
		Expect(runs).To(BeZero())
	})
})
