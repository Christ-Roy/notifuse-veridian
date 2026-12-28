import { Form, Input, Button, Card, App, Space } from 'antd'
import { useAuth } from '../contexts/AuthContext'
import { useNavigate, useSearch } from '@tanstack/react-router'
import { useState, useEffect, useCallback, useRef } from 'react'
import { authService } from '../services/api/auth'
import { SignInRequest, VerifyCodeRequest } from '../services/api/types'
import { MainLayout } from '../layouts/MainLayout'
import { useLingui } from '@lingui/react/macro'
import { VeridianLogo } from '../components/veridian_logo'
import { VeridianOAuthButtons } from '../components/veridian_oauth_buttons'
import { HUB_SIGNIN_ERROR, useSilentSignin, useVeridianSignin } from '../components/veridian_signin_gate'
import { clearBounceMarks } from '../lib/veridian_auto_bounce'

export function SignInPage() {
  const { t } = useLingui()
  const { signin } = useAuth()
  const navigate = useNavigate()
  const search = useSearch({ from: '/console/signin' })
  const [email, setEmail] = useState('')
  const [showCodeInput, setShowCodeInput] = useState(false)
  const [loading, setLoading] = useState(false)
  const [resendLoading, setResendLoading] = useState(false)
  const { message } = App.useApp()
  const [form] = Form.useForm()
  const hasAutoSubmitted = useRef(false)
  // Connexion par le Hub seul (§6bis.8.0.1) : rebond depuis cette page, code par mail derrière un lien en mode géré.
  const veridianSignin = useVeridianSignin(search.email)
  // Cas 61 : tentative silencieuse avant tout affichage (rien à montrer pendant la décision).
  const silentPending = useSilentSignin(search.next)

  const handleCodeSubmit = useCallback(
    async (values: { code: string }, emailToUse?: string) => {
      try {
        setLoading(true)
        const data: VerifyCodeRequest = {
          email: emailToUse || email,
          code: values.code
        }

        const response = await authService.verifyCode(data)
        const { token } = response
        // Use the existing signin function for now
        // This might need to be updated in AuthContext
        await signin(token)
        clearBounceMarks()
        message.success(t`Successfully signed in`)

        // Add a small delay to ensure auth state is updated before navigation
        setTimeout(() => {
          navigate({ to: '/console' })
        }, 100)
      } catch (error) {
        const errorMessage = error instanceof Error ? error.message : t`Failed to verify code`
        message.error(errorMessage)
      } finally {
        setLoading(false)
      }
    },
    [email, signin, message, navigate, t]
  )

  const handleEmailSubmit = useCallback(
    async (values: SignInRequest) => {
      try {
        setLoading(true)
        const response = await authService.signIn(values)

        // Log code if present (for development)
        if (response.code && response.code !== '') {
          console.log('Magic code for development:', response.code)

          // Auto-submit the code in development
          setEmail(values.email)
          await handleCodeSubmit({ code: response.code }, values.email)
          return
        }

        setEmail(values.email)
        setShowCodeInput(true)
        message.success(t`Magic code sent to your email`)
      } catch (error) {
        const errorMessage = error instanceof Error ? error.message : t`Failed to send magic code`
        if (errorMessage === HUB_SIGNIN_ERROR) {
          message.info(t`This account signs in with Veridian: use « Continue with my Veridian account ».`)
          return
        }
        message.error(errorMessage)
      } finally {
        setLoading(false)
      }
    },
    [handleCodeSubmit, message, t]
  )

  // Initialize email from URL parameter or demo mode
  useEffect(() => {
    // Prevent multiple auto-submissions
    if (hasAutoSubmitted.current) return

    let emailToUse = ''

    if (search.email) {
      // URL parameter takes priority
      emailToUse = search.email
    } else if ((window as unknown as Record<string, unknown>).demo === true) {
      // Demo mode fallback
      emailToUse = 'demo@notifuse.com'
    }

    if (emailToUse) {
      hasAutoSubmitted.current = true
      setEmail(emailToUse)
      form.setFieldsValue({ email: emailToUse })
      // Automatically submit the form if email is determined
      handleEmailSubmit({ email: emailToUse })
    }
  }, [search.email, form, handleEmailSubmit])

  const handleResendCode = async () => {
    try {
      setResendLoading(true)
      const response = await authService.signIn({ email })

      // Log code if present (for development)
      if (response.code) {
        console.log('⚡ Magic code for development:', response.code)

        // Auto-submit the code in development
        await handleCodeSubmit({ code: response.code }, email)
        return
      }

      message.success(t`New magic code sent to your email`)
    } catch (error) {
      const errorMessage = error instanceof Error ? error.message : t`Failed to resend magic code`
      message.error(errorMessage)
    } finally {
      setResendLoading(false)
    }
  }

  if (silentPending) return null

  return (
    <MainLayout>
      <div className="flex flex-col items-center justify-center h-[calc(100vh-48px)]">
        {/* === Veridian patch — wordmark veridian.mail (ticket DA 2026-05-22) */}
        <div style={{ marginBottom: 24 }}>
          <VeridianLogo size={28} />
        </div>
        <Card title={t`Sign In`} style={{ width: 'min(400px, calc(100vw - 32px))' }}>
          {!showCodeInput ? (
            <>
              {/* === Veridian patch — boutons OAuth Hub (CONTRAT-HUB §6bis.8.1) */}
              <VeridianOAuthButtons />
              {!veridianSignin.localOpen ? (
                <Button type="link" block onClick={veridianSignin.openLocal} data-testid="signin-local-toggle"
                  // Le libellé français dépasse la carte sur une ligne : il passe à la ligne (28/12, vu en préproduction).
                  style={{ height: 'auto', whiteSpace: 'normal' }}>
                  {t`Sign in with a code sent by email (account without Veridian)`}
                </Button>
              ) : (
              <Form
                form={form}
                name="email"
                onFinish={handleEmailSubmit}
                layout="vertical"
                initialValues={{ email }}
              >
                <Form.Item
                  label={t`Email`}
                  name="email"
                  rules={[
                    { required: true, message: t`Please input your email!` },
                    { type: 'email', message: t`Please enter a valid email!` }
                  ]}
                >
                  <Input placeholder={t`Email`} type="email" />
                </Form.Item>

                <Form.Item>
                  <Button type="primary" htmlType="submit" block loading={loading}>
                    {t`Send Magic Code`}
                  </Button>
                </Form.Item>
              </Form>
              )}
            </>
          ) : (
            <>
              <p style={{ marginBottom: 24 }}>{t`Enter the 6-digit code sent to ${email}`}</p>
              <Form name="code" onFinish={handleCodeSubmit} layout="vertical">
                <Form.Item
                  name="code"
                  rules={[
                    { required: true, message: t`Please input the magic code!` },
                    {
                      pattern: /^\d{6}$/,
                      message: t`Please enter a valid 6-digit code!`
                    }
                  ]}
                >
                  <Input
                    placeholder="000000"
                    maxLength={6}
                    style={{ textAlign: 'center', letterSpacing: '0.5em' }}
                  />
                </Form.Item>

                <Form.Item>
                  <Button type="primary" htmlType="submit" block loading={loading}>
                    {t`Verify Code`}
                  </Button>
                </Form.Item>

                <Space style={{ width: '100%', justifyContent: 'space-between' }}>
                  <Button
                    type="link"
                    onClick={() => setShowCodeInput(false)}
                    style={{ padding: 0 }}
                  >
                    {t`Use a different email`}
                  </Button>
                  <Button
                    type="link"
                    onClick={handleResendCode}
                    loading={resendLoading}
                    style={{ padding: 0 }}
                  >
                    {t`Resend code`}
                  </Button>
                </Space>
              </Form>
            </>
          )}
        </Card>
      </div>
    </MainLayout>
  )
}
