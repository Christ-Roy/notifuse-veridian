// Veridian : bouton Google conforme à sa charte (developers.google.com/identity/branding-guidelines, relue le 30/12/2026) :
// fond #FFFFFF, bord 1 px #747775, texte #1F1F1F en 14/20 medium, « G » en couleurs de 18 px, 12 px avant le logo, 10 px après, 12 px à
// droite. Le libellé fait partie de la charte (« Continuer avec Google »). Le logo ne se recolore pas et ne s'affiche jamais seul.
// Mêmes tracés que le Hub (components/auth/provider-icons.tsx). Couleurs en dur : ce sont celles d'une marque, pas de notre thème.
import { Button } from 'antd'
import { useLingui } from '@lingui/react/macro'

function GoogleG() {
  return (
    <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="18" height="18" aria-hidden="true" style={{ display: 'block' }}>
      <path fill="#4285F4" d="M22.56 12.25c0-.78-.07-1.53-.2-2.25H12v4.26h5.92c-.26 1.37-1.04 2.53-2.21 3.31v2.77h3.57c2.08-1.92 3.28-4.74 3.28-8.09z" />
      <path fill="#34A853" d="M12 23c2.97 0 5.46-.98 7.28-2.66l-3.57-2.77c-.98.66-2.23 1.06-3.71 1.06-2.86 0-5.29-1.93-6.16-4.53H2.18v2.84C3.99 20.53 7.7 23 12 23z" />
      <path fill="#FBBC05" d="M5.84 14.09c-.22-.66-.35-1.36-.35-2.09s.13-1.43.35-2.09V7.07H2.18C1.43 8.55 1 10.22 1 12s.43 3.45 1.18 4.93l2.85-2.22.81-.62z" />
      <path fill="#EA4335" d="M12 5.38c1.62 0 3.06.56 4.21 1.64l3.15-3.15C17.45 2.09 14.97 1 12 1 7.7 1 3.99 3.47 2.18 7.07l3.66 2.84c.87-2.6 3.3-4.53 6.16-4.53z" />
    </svg>
  )
}

export function VeridianGoogleButton({ onClick, loading }: { onClick: () => void; loading?: boolean }) {
  const { t } = useLingui()
  return (
    <Button
      onClick={onClick}
      disabled={loading}
      aria-busy={loading}
      data-veridian-connect-gmail
      style={{
        display: 'inline-flex',
        alignItems: 'center',
        gap: 10,
        height: 40,
        padding: '0 12px',
        background: '#FFFFFF',
        border: '1px solid #747775',
        color: '#1F1F1F',
        fontFamily: "'Google Sans', Roboto, Arial, sans-serif",
        fontSize: 14,
        lineHeight: '20px',
        fontWeight: 500,
        boxShadow: 'none',
        opacity: loading ? 0.6 : 1
      }}
    >
      <GoogleG />
      <span>{t`Continue with Google`}</span>
    </Button>
  )
}
