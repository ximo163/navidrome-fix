package scanner

import (
	"context"

	"github.com/navidrome/navidrome/db"
	"github.com/navidrome/navidrome/persistence"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("phaseFolders", func() {
	Describe("finalize", func() {
		It("does not treat a cancelled walk as a complete one", func() {
			ctx, cancel := context.WithCancel(GinkgoT().Context())
			phase := createPhaseFolders(ctx, &scanState{}, persistence.New(db.Db()))
			cancel()

			Expect(phase.finalize(nil)).To(MatchError(context.Canceled))
		})
	})
})
