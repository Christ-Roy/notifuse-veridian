package effacement

import "context"

// Porte des essais : ils montent la base par les migrations, qui dépendent de ce paquet, donc ils vivent dehors.
var Cite = cite

func (r *Registre) Tables(ctx context.Context) (out [][2]string, err error) {
	cols, err := r.tables(ctx)
	for _, c := range cols {
		out = append(out, [2]string{c.table, c.nom})
	}
	return out, err
}
