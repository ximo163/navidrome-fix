package persistence

import (
	"context"
	"time"

	. "github.com/navidrome/navidrome/db/sqlb"
	"github.com/navidrome/navidrome/model"
	"github.com/navidrome/navidrome/model/id"
)

type trashRepository struct {
	sqlRepository
}

func newTrashRepository(db DBTX) model.TrashRepository {
	return &trashRepository{newRepository[model.TrashItem](db, "trash_item", tableConfig{})}
}

// notInTrash excludes tracks that only miss their file because it is in the trash. The scanner and the
// missing files clean-up must leave them alone, or restoring them would lose their history.
func notInTrash() Sqlizer {
	return Expr("media_file.id not in (select media_file_id from trash_item)")
}

func (r *trashRepository) Add(ctx context.Context, item *model.TrashItem) error {
	item.ID = id.NewRandom()
	item.DeletedAt = time.Now()
	_, err := r.executeSQL(ctx, Insert(r.tableName).Model(item))
	return err
}

func (r *trashRepository) Get(ctx context.Context, id string) (*model.TrashItem, error) {
	item, err := r.queryOne[model.TrashItem](ctx, r.newSelect(ctx).Columns("*").Where(Eq{"id": id}))
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (r *trashRepository) GetAll(ctx context.Context, libraryIDs []int) (model.TrashItems, error) {
	sel := r.newSelect(ctx).Columns("*").OrderBy("deleted_at desc", "id")
	if libraryIDs != nil {
		sel = sel.Where(Eq{"library_id": libraryIDs})
	}
	return r.queryAll[model.TrashItems](ctx, sel)
}

func (r *trashRepository) Delete(ctx context.Context, id string) error {
	return r.deleteByID(ctx, id)
}
