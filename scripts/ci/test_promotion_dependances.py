#!/usr/bin/env python3
"""Éprouve promotion-dependances.py : chaque refus est provoqué, et le seul cas promu est le bon."""
import importlib.util
import os
import sys
import unittest

ICI = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location("promo", os.path.join(ICI, "promotion-dependances.py"))
promo = importlib.util.module_from_spec(spec)
spec.loader.exec_module(promo)

D, F = "dependabot[bot]", "github-actions[bot]"


def c(sha, auteur, sujet, *fichiers):
    return {"sha": sha * 8, "auteur": auteur, "sujet": sujet, "fichiers": list(fichiers)}


DEP = c("d", D, "chore(deps): bump x from 1.0.0 to 1.0.1", "console/package-lock.json")
TRIVY = c("t", "veridian-cron-trivy", "chore(security): cron-trivy CVE report", "todo/SECURITY-CVE.md")
LOW = c("l", "Christ-Roy", "[risk:low] fix(boite): x\n\ncorps", "internal/x.go")
ROUGE = c("r", "Christ-Roy", "feat(throttle): change la cascade", "internal/service/queue/x.go")
CORPS_SEUL = c("b", "Christ-Roy", "feat: y\n\n[risk:low] glissé dans le corps", "internal/y.go")


class Decision(unittest.TestCase):
    def ok(self, commits, ev="workflow_dispatch", ref="refs/heads/veridian", acteur=F):
        return promo.decider(ev, ref, acteur, commits)[0]

    def test_promeut_dependabot_seul(self):
        self.assertTrue(self.ok([DEP]))

    def test_promeut_derriere_doc_et_risk_low_et_autre_dependabot(self):
        self.assertTrue(self.ok([TRIVY, LOW, c("e", D, "chore(deps): z", "go.sum"), DEP]))

    def test_refuse_un_commit_rouge_cache(self):
        self.assertFalse(self.ok([LOW, ROUGE, DEP]))

    def test_refuse_risk_low_dans_le_corps_seulement(self):
        self.assertFalse(self.ok([CORPS_SEUL, DEP]))

    def test_refuse_tete_pas_dependabot(self):
        self.assertFalse(self.ok([DEP, LOW]))

    def test_refuse_un_humain_qui_relance(self):
        self.assertFalse(self.ok([DEP], acteur="Christ-Roy"))

    def test_refuse_un_push(self):
        self.assertFalse(self.ok([DEP], ev="push"))

    def test_refuse_une_autre_branche(self):
        self.assertFalse(self.ok([DEP], ref="refs/heads/main"))

    def test_refuse_rien_a_promouvoir(self):
        self.assertFalse(self.ok([]))

    def test_commit_sans_fichier_n_est_pas_de_la_doc(self):
        self.assertFalse(self.ok([c("v", "x", "merge vide"), DEP]))

    def test_mesure_ratee_est_non_aboutie(self):
        os.environ.update(GITHUB_EVENT_NAME="workflow_dispatch", GITHUB_ACTOR=F, GITHUB_REF="refs/heads/veridian",
                          GITHUB_REPOSITORY="x/y", GITHUB_SHA="0" * 40, URL_VERSION="http://127.0.0.1:9/api/version")
        self.assertEqual(promo.main(), 2)


if __name__ == "__main__":
    sys.exit(0 if unittest.main(exit=False, verbosity=1).result.wasSuccessful() else 1)
