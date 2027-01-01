package bodylimit

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// zeros : un corps de n octets, sans les garder en mémoire.
func zeros(n int64) io.Reader { return io.LimitReader(vide{}, n) }

type vide struct{}

func (vide) Read(p []byte) (int, error) { return len(p), nil }

// Par un vrai serveur et un gestionnaire qui lit tout, comme ceux de Mail.
func TestBorner(t *testing.T) {
	var lus atomic.Int64
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := io.Copy(io.Discard, r.Body)
		lus.Store(n)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	Durcir(srv.Config)
	srv.Start()
	defer srv.Close()
	envoyer := func(n int64, annonce bool, jeton string) int {
		lus.Store(0)
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/webhooks/email", zeros(n))
		require.NoError(t, err)
		if annonce {
			req.ContentLength = n
		}
		if jeton != "" {
			req.Header.Set("Authorization", jeton)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil { // le serveur a fermé pendant l'envoi : le corps est refusé
			return http.StatusRequestEntityTooLarge
		}
		defer res.Body.Close()
		return res.StatusCode
	}
	require.Equal(t, 200, envoyer(Anonyme, true, ""))
	require.Equal(t, Anonyme, lus.Load())
	require.Equal(t, 413, envoyer(Anonyme+1, true, ""), "taille annoncée")
	require.Zero(t, lus.Load(), "refusé avant toute lecture")
	require.NotEqual(t, 200, envoyer(3*Anonyme, false, ""), "taille cachée")
	require.LessOrEqual(t, lus.Load(), Anonyme, "jamais plus que la borne en mémoire")
	require.Equal(t, 200, envoyer(Anonyme+1, true, "Bearer x"), "un import identifié passe")
	require.Equal(t, 413, envoyer(Identifie+1, true, "Bearer x"))
}

func TestBorner_ReponseLisible(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/subscribe", strings.NewReader("x"))
	r.ContentLength = Anonyme + 1
	w := httptest.NewRecorder()
	Borner(http.NotFoundHandler()).ServeHTTP(w, r)
	require.Equal(t, 413, w.Code)
	require.Contains(t, w.Body.String(), "VERIDIAN_CORPS_TROP_GRAND")
}

// Un flux (réponse longue) n'est pas coupé, et reste vidable au fil de l'eau.
func TestDurcir_FluxIntact(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "un\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	Durcir(srv.Config)
	srv.Start()
	defer srv.CloseClientConnections()
	res, err := http.Get(srv.URL)
	require.NoError(t, err)
	defer res.Body.Close()
	ligne, err := bufio.NewReader(res.Body).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "un\n", ligne)
}

// Des en-têtes qui n'arrivent jamais en entier ne tiennent pas la connexion.
func TestDurcir_EntetesLents(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	Durcir(srv.Config)
	require.Equal(t, entetes, srv.Config.ReadHeaderTimeout)
	srv.Config.ReadHeaderTimeout = 300 * time.Millisecond
	srv.Start()
	defer srv.Close()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	require.NoError(t, err)
	defer c.Close()
	_, err = io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\n")
	require.NoError(t, err)
	require.NoError(t, c.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, err = io.ReadAll(c)
	require.NoError(t, err, "le serveur ferme lui-même")
}
