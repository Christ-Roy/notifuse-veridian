package mailbox

import (
	"context"
	"strings"
)

// Count : combien de messages List rendrait pour ce filtre, toutes pages confondues. Même filtre, donc même nombre que la liste ouverte
// (fiche 130). La recherche dans les corps n'est pas comptée : elle se fait en mémoire.
func (s *Store) Count(ctx context.Context, ws string, f Filter) (int, error) {
	db, err := s.db(ctx, ws)
	if err != nil {
		return 0, err
	}
	var args []any
	where := f.where(&args, true)
	if extra := f.interestWhere(&args, nil); len(extra) > 0 {
		if where == "" {
			where = " WHERE "
		} else {
			where += " AND "
		}
		where += strings.Join(extra, " AND ")
	}
	var n int
	err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM veridian_mail_message`+where, args...).Scan(&n)
	return n, err
}
