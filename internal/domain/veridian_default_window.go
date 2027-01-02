package domain

import "strings"

// Une boîte qui devient commerciale sans aucune heure d'envoi, ni sur elle ni sur son espace, enverrait jour et nuit (mesuré le 02/01/2027 : 1 159
// mails d'un client partis entre 20 h et 7 h en un mois). Elle reçoit une fenêtre ordinaire, écrite sur la boîte : visible à l'écran, modifiable,
// effaçable. Jamais rétroactif : une boîte déjà commerciale garde ce que son propriétaire a choisi.

// VeridianDefaultSendingWindow : du lundi au vendredi, de 9 h à 18 h, à l'heure de l'espace. Un espace resté en UTC n'a pas choisi : heure de Paris.
func (w *Workspace) VeridianDefaultSendingWindow() *VeridianSendingWindow {
	tz := ""
	if w != nil {
		tz = strings.TrimSpace(w.Settings.Timezone)
	}
	if tz == "" || strings.EqualFold(tz, "UTC") {
		tz = "Europe/Paris"
	}
	return &VeridianSendingWindow{Days: []int{1, 2, 3, 4, 5}, StartHour: 9, EndHour: 18, Timezone: tz}
}

// veridianCommercialIDs : les boîtes commerciales du moment.
func (w *Workspace) veridianCommercialIDs() map[string]bool {
	out := map[string]bool{}
	if w != nil {
		for _, p := range w.VeridianMarketingEmailProfiles() {
			out[p.IntegrationID] = true
		}
	}
	return out
}

// veridianFillDefaultWindows pose la fenêtre ordinaire sur les boîtes devenues commerciales depuis avant. Rend celles qui l'ont reçue.
func (w *Workspace) veridianFillDefaultWindows(avant map[string]bool) (posees []string) {
	if w == nil || w.Settings.VeridianSendingWindow.IsValid() {
		return nil
	}
	devenues := w.veridianCommercialIDs()
	for i := range w.Integrations {
		in := &w.Integrations[i]
		if devenues[in.ID] && !avant[in.ID] && !in.EmailProvider.VeridianSendingWindow.IsValid() {
			in.EmailProvider.VeridianSendingWindow = w.VeridianDefaultSendingWindow()
			posees = append(posees, in.ID)
		}
	}
	return posees
}

// VeridianFillDefaultWindowsFor : la même règle quand les réglages de l'espace changent d'un bloc. À appeler avant de les appliquer.
func (w *Workspace) VeridianFillDefaultWindowsFor(nouveaux WorkspaceSettings) []string {
	if w == nil {
		return nil
	}
	avant, anciens := w.veridianCommercialIDs(), w.Settings
	w.Settings = nouveaux
	defer func() { w.Settings = anciens }()
	return w.veridianFillDefaultWindows(avant)
}
