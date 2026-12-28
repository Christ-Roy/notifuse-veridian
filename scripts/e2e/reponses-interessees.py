#!/usr/bin/env python3
"""Range des réponses déjà classées « intéressées » dans un espace de PRÉPRODUCTION, puis attend l'accord du Hub (fiche 122).

    reponses-interessees.py <espace> <id de la séquence> [--personnes 3] [--label rdv] [--attendre 180]
Une personne à la fois, comme dans la vraie vie : le Hub doit voir 1, puis 2, puis 3. Seuls la lecture IMAP et le classifieur ne sont pas joués.
La séquence doit porter un plafond (`automations_set_daily_cap`) et l'espace être au plan gratuit, sinon rien n'est annoncé.
Sortie : 0 chaque total accepté par le Hub, 1 un total resté sans accord, 2 non abouti."""
import argparse
import os
import re
import subprocess
import sys
import time
import uuid

PSQL = [os.path.expanduser("~/.local/opt/k8s/kubectl"), "--kubeconfig", os.path.expanduser("~/.kube/veridian.yaml"), "-n", "notifuse-staging",
        "exec", "-i", "deploy/notifuse-staging-db", "--", "psql", "-U", "postgres", "-v", "ON_ERROR_STOP=1", "-Atq", "-d"]


def valide(espace, sequence, label):
    """Ces valeurs entrent dans du SQL : rien d'autre que des identifiants."""
    return bool(re.fullmatch(r"[a-z0-9_]{1,40}", espace) and re.fullmatch(r"[A-Za-z0-9_-]{1,36}", sequence) and label in ("achat", "rdv", "devis", "info"))


def sql(espace, q):
    p = subprocess.run(PSQL + [f"notifuse_ws_{espace}"], input=q, capture_output=True, text=True, timeout=60)
    if p.returncode:
        print("NON ABOUTI :", p.stderr.strip()[-300:])
        sys.exit(2)
    return p.stdout.strip()


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("espace")
    ap.add_argument("sequence")
    ap.add_argument("--personnes", type=int, default=3)
    ap.add_argument("--label", default="rdv")
    ap.add_argument("--attendre", type=int, default=180)
    a = ap.parse_args()
    if not valide(a.espace, a.sequence, a.label):
        print("NON ABOUTI : espace, séquence ou label refusé")
        return 2
    lu = f"SELECT hub_compte FROM veridian_automation_daily_cap WHERE automation_id = '{a.sequence}'"
    if sql(a.espace, lu) == "":
        print("NON ABOUTI : cette séquence ne porte aucun plafond, le Hub ne serait jamais prévenu")
        return 2
    for n in range(1, a.personnes + 1):
        avant, i = int(sql(a.espace, lu)), uuid.uuid4().hex
        contact = f"reponse-{i[:10]}@exemple.test"
        sql(a.espace, f"""INSERT INTO veridian_mail_message (id, workspace_id, direction, kind, message_id, thread_id, contact_email, from_addr, subject,
            received_at, occurred_at, link, dedup_key, interest_label, interest_at) VALUES ('{i}', '{a.espace}', 'in', 'reply_human', '<{i}@exemple.test>',
            't_{i}', '{contact}', '{contact}', 'Re: essai fiche 122', now(), now(), '{{"automation_id":"{a.sequence}"}}', 'mid:{i}', '{a.label}', now())""")
        fin, vu = time.time() + a.attendre, avant
        while vu <= avant and time.time() < fin:
            time.sleep(5)
            vu = int(sql(a.espace, lu))
        print(f"{'OK   ' if vu > avant else 'ÉCHEC'} personne {n} : total accepté par le Hub {vu}", flush=True)
        if vu <= avant:
            return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
