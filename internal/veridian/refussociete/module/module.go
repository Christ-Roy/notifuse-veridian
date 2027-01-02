// Package module branche refussociete sur l'application. À part, parce que le service d'effacement utilise les règles de refussociete.
package module

import (
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/platform"
	"github.com/Notifuse/notifuse/internal/veridian/refussociete"
)

func init() {
	platform.Register(platform.Capability{Name: "refussociete", Wire: func(h platform.Host) error {
		if h.DB() == nil || h.WorkspaceRepository() == nil || h.Config() == nil {
			h.Logger().Warn("refussociete: capacité inactive, application assemblée sans base")
			return nil
		}
		r := Depuis(h)
		go func() {
			t := time.NewTicker(refussociete.Rythme)
			defer t.Stop()
			for {
				select {
				case <-h.ShutdownContext().Done():
					return
				case <-t.C:
					if !h.IsLeader() {
						continue
					}
					if err := r.Passer(h.ShutdownContext()); err != nil {
						r.Log.WithField("error", err.Error()).Error("Refus d'un compte effacé non rendus")
					}
				}
			}
		}()
		return nil
	}})
}

// Depuis monte le rendeur sur l'application.
func Depuis(h platform.Host) *refussociete.Rendeur {
	return &refussociete.Rendeur{Systeme: h.DB(), Espaces: h.WorkspaceRepository(), Maison: []string{h.Config().RootEmail, h.Config().VeridianDefaultCoOwnerEmail}, Log: h.Logger()}
}
