// Login page (v2, contract §8.3): password login | key login tabs, no server address,
// no registration link, no explanatory footnotes (details live in 3 s InfoTips).
import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { ApiError, createKeyChallenge, keyLogin, login } from '../lib/api';
import { desktop, isDesktop } from '../lib/bridge';
import { keyLoginWithRetry } from '../lib/keyLogin';
import { keyFingerprint } from '../lib/publish';
import type { LoginResponse } from '../types';
import { InfoTip } from './InfoTip';
import { IconCopy, IconKey, IconRefresh } from './icons';
import { Notice } from './ui';

type Mode = 'password' | 'key';

interface LoginViewProps {
  serverUrl: string;
  onLogin: (resp: LoginResponse) => void;
}

interface KeyState {
  loading: boolean;
  loaded: boolean;
  hasKey: boolean;
  publicKey: string;
  error: string;
}

const KEY_TIP =
  '把公钥绑定到账号：登录后在「设置 → 登录密钥」中绑定，或请管理员在 Web 管理后台的「用户」里设置公钥。每个账号可绑定一个公钥，换本机登录前请重新绑定。';

function errorMessage(err: unknown): string {
  if (err instanceof ApiError) return err.message;
  if (err instanceof Error) return err.message;
  return String(err ?? '未知错误');
}

export function LoginView({ serverUrl, onLogin }: LoginViewProps) {
  const desktopMode = isDesktop();
  const [mode, setMode] = useState<Mode>('password');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [showPassword, setShowPassword] = useState(false);
  const [busy, setBusy] = useState<'' | 'password' | 'key' | 'generate'>('');
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [keyState, setKeyState] = useState<KeyState>({ loading: false, loaded: false, hasKey: false, publicKey: '', error: '' });

  const loadKeyStatus = useCallback(async () => {
    if (!desktopMode) return;
    setKeyState((s) => ({ ...s, loading: true, error: '' }));
    try {
      const st = await desktop.authKeyStatus();
      setKeyState({ loading: false, loaded: true, hasKey: st.hasKey, publicKey: st.publicKey, error: '' });
    } catch (err) {
      setKeyState({ loading: false, loaded: true, hasKey: false, publicKey: '', error: errorMessage(err) });
    }
  }, [desktopMode]);

  useEffect(() => {
    if (mode === 'key' && !keyState.loaded) void loadKeyStatus();
  }, [mode, keyState.loaded, loadKeyStatus]);

  const switchMode = (next: Mode) => {
    if (next === mode) return;
    setMode(next);
    setError('');
    setNotice('');
  };

  const submitPassword = async (e: FormEvent) => {
    e.preventDefault();
    if (busy) return;
    const user = username.trim();
    if (!user || !password) {
      setError('请输入用户名和密码');
      return;
    }
    setBusy('password');
    setError('');
    try {
      const resp = await login(serverUrl, user, password);
      setPassword('');
      onLogin(resp);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy('');
    }
  };

  const doKeyLogin = async () => {
    if (busy) return;
    const user = username.trim();
    if (!user) {
      setError('请输入用户名');
      return;
    }
    if (!desktopMode) {
      setError('密钥登录仅桌面客户端可用');
      return;
    }
    setBusy('key');
    setError('');
    setNotice('');
    try {
      const resp = await keyLoginWithRetry(serverUrl, user, {
        challenge: createKeyChallenge,
        sign: ({ username: u, challengeId, nonce }) => desktop.authKeySignChallenge(u, challengeId, nonce),
        login: keyLogin,
      });
      onLogin(resp);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy('');
    }
  };

  const generateKey = async () => {
    if (busy) return;
    setBusy('generate');
    setError('');
    setNotice('');
    try {
      const info = await desktop.authKeyGenerate(false);
      setKeyState({ loading: false, loaded: true, hasKey: true, publicKey: info.publicKey, error: '' });
      setNotice('已生成登录密钥，请绑定到账号后再登录');
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy('');
    }
  };

  const copyPublicKey = async () => {
    if (!keyState.publicKey) return;
    try {
      await navigator.clipboard.writeText(keyState.publicKey);
      setNotice('公钥已复制');
    } catch {
      setError('无法访问剪贴板，请手动选择公钥文本复制');
    }
  };

  const submitKey = async (e: FormEvent) => {
    e.preventDefault();
    await doKeyLogin();
  };

  const keyBusy = busy === 'key' || busy === 'generate';

  return (
    <div className="login-screen">
      <div className="login-card">
        <div className="login-brand">
          <div className="brand-logo" aria-hidden="true">
            C
          </div>
          <div className="login-brand-text">
            <h1>Crew Platform</h1>
            <InfoTip tip="私有游戏平台：账号由管理员创建，不提供自助注册。" side="bottom" align="start">
              <span className="info-dot" tabIndex={0} aria-label="关于 Crew Platform">
                i
              </span>
            </InfoTip>
          </div>
        </div>

        <div className="login-tabs" role="tablist" aria-label="登录方式">
          <button
            type="button"
            role="tab"
            aria-selected={mode === 'password'}
            className={`login-tab ${mode === 'password' ? 'active' : ''}`}
            onClick={() => switchMode('password')}
          >
            密码登录
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={mode === 'key'}
            className={`login-tab ${mode === 'key' ? 'active' : ''}`}
            onClick={() => switchMode('key')}
          >
            密钥登录
          </button>
        </div>

        {mode === 'password' ? (
          <form className="login-form" onSubmit={submitPassword}>
            <label className="field">
              <span className="field-label">用户名</span>
              <input
                type="text"
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                autoComplete="username"
                autoCapitalize="none"
                spellCheck={false}
                placeholder="用户名"
                disabled={busy !== ''}
              />
            </label>
            <label className="field">
              <span className="field-label">密码</span>
              <div className="input-with-btn">
                <input
                  type={showPassword ? 'text' : 'password'}
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  autoComplete="current-password"
                  placeholder="密码"
                  disabled={busy !== ''}
                />
                <button type="button" className="btn btn-ghost btn-small" onClick={() => setShowPassword((v) => !v)}>
                  {showPassword ? '隐藏' : '显示'}
                </button>
              </div>
            </label>
            {error ? <Notice kind="error">{error}</Notice> : null}
            {notice ? <Notice kind="info">{notice}</Notice> : null}
            <button type="submit" className="btn btn-primary btn-block" disabled={busy !== ''}>
              {busy === 'password' ? '登录中…' : '登录'}
            </button>
          </form>
        ) : (
          <form className="login-form" onSubmit={submitKey}>
            <label className="field">
              <span className="field-label">用户名</span>
              <input
                type="text"
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                autoComplete="username"
                autoCapitalize="none"
                spellCheck={false}
                placeholder="用户名"
                disabled={keyBusy}
              />
            </label>

            {!desktopMode ? (
              <Notice kind="warn">密钥登录仅桌面客户端可用：请在 Crew Platform 桌面客户端中运行。</Notice>
            ) : keyState.error ? (
              <Notice kind="error">{keyState.error}</Notice>
            ) : !keyState.loaded || keyState.loading ? (
              <Notice kind="info">正在读取本机密钥…</Notice>
            ) : keyState.hasKey ? (
              <div className="key-card">
                <div className="key-card-head">
                  <span className="key-icon" aria-hidden="true">
                    <IconKey width={16} height={16} />
                  </span>
                  <span className="key-title">本机登录密钥</span>
                  <InfoTip tip={KEY_TIP} side="bottom" align="end">
                    <span className="info-dot" tabIndex={0} aria-label="如何绑定公钥">
                      i
                    </span>
                  </InfoTip>
                </div>
                <div className="key-fingerprint" aria-label="公钥指纹">
                  {keyFingerprint(keyState.publicKey)}
                </div>
                <div className="key-actions">
                  <button type="button" className="btn btn-ghost btn-small" onClick={() => void copyPublicKey()} disabled={keyBusy}>
                    <IconCopy width={14} height={14} />
                    <span>复制公钥</span>
                  </button>
                  <button type="button" className="btn btn-ghost btn-small" onClick={() => void loadKeyStatus()} disabled={keyBusy}>
                    <IconRefresh width={14} height={14} />
                    <span>刷新</span>
                  </button>
                </div>
              </div>
            ) : (
              <div className="key-card">
                <div className="key-card-head">
                  <span className="key-icon" aria-hidden="true">
                    <IconKey width={16} height={16} />
                  </span>
                  <span className="key-title">尚未生成登录密钥</span>
                  <InfoTip tip={KEY_TIP} side="bottom" align="end">
                    <span className="info-dot" tabIndex={0} aria-label="如何绑定公钥">
                      i
                    </span>
                  </InfoTip>
                </div>
                <button type="button" className="btn btn-ghost btn-small" onClick={() => void generateKey()} disabled={keyBusy}>
                  {busy === 'generate' ? '生成中…' : '生成登录密钥'}
                </button>
              </div>
            )}

            {error ? <Notice kind="error">{error}</Notice> : null}
            {notice ? <Notice kind="info">{notice}</Notice> : null}

            <button
              type="submit"
              className="btn btn-primary btn-block"
              disabled={!desktopMode || keyBusy || !keyState.hasKey}
            >
              {busy === 'key' ? '登录中…' : '使用本机密钥登录'}
            </button>
          </form>
        )}
      </div>
    </div>
  );
}
