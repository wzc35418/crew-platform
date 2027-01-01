// Settings (v2, contract §8.3): display name (chat + GBE account sync), language,
// overlay toggle, login key card. Everything else was removed; no server settings.
import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react';
import type { CrewApi } from '../lib/api';
import { desktop, isDesktop } from '../lib/bridge';
import { keyFingerprint } from '../lib/publish';
import type { PushToast, Session, Settings, SyncAccountNameResult, User } from '../types';
import { InfoTip } from './InfoTip';
import { IconCopy, IconKey, IconRefresh } from './icons';
import { Badge, Field, Modal, Notice, Spinner } from './ui';

interface SettingsViewProps {
  api: CrewApi;
  session: Session;
  pushToast: PushToast;
  onUserUpdated: (user: User) => void;
}

const LANGUAGES: Array<{ value: string; label: string }> = [
  { value: 'schinese', label: '简体中文（schinese）' },
  { value: 'tchinese', label: '繁體中文（tchinese）' },
  { value: 'english', label: 'English（english）' },
];

const OVERLAY_TIP =
  '开启：以 steamclient 模式安装 GBE（保留原始 steam_api64.dll，经 steamclient_loader_x64.exe 启动，支持 Steam 覆盖层）。关闭：以 regular 模式安装（替换 steam_api64.dll）。';
const NAME_TIP = '显示名用于聊天、游戏内 GBE 账号名（account_name）与在线成员列表；保存后会同步更新库内所有已安装 GBE 的游戏。';
const BIND_TIP =
  '账号可绑定一个 Ed25519 公钥用于密钥登录。绑定后可在登录页的「密钥登录」使用本机私钥登录；重新生成密钥会替换本机密钥，需重新绑定。';

function errorMessage(err: unknown): string {
  if (err instanceof Error) return err.message;
  return String(err ?? '未知错误');
}

interface KeyInfo {
  loading: boolean;
  hasKey: boolean;
  publicKey: string;
  error: string;
}

export function SettingsView({ api, session, pushToast, onUserUpdated }: SettingsViewProps) {
  const desktopMode = isDesktop();
  const initialName = session.user.displayName || session.user.username;
  const [displayName, setDisplayName] = useState(initialName);
  const [nameBusy, setNameBusy] = useState(false);
  const [nameError, setNameError] = useState('');
  const [syncReport, setSyncReport] = useState<SyncAccountNameResult | null>(null);

  const [settings, setSettings] = useState<Settings | null>(null);
  const [settingsBusy, setSettingsBusy] = useState(false);
  const [settingsError, setSettingsError] = useState('');

  const [keyInfo, setKeyInfo] = useState<KeyInfo>({ loading: false, hasKey: false, publicKey: '', error: '' });
  const [keyBusy, setKeyBusy] = useState<'' | 'generate' | 'bind' | 'copy' | 'import' | 'clear'>('');
  const [keyError, setKeyError] = useState('');
  const [keyNotice, setKeyNotice] = useState('');
  const [regenOpen, setRegenOpen] = useState(false);
  const [importOpen, setImportOpen] = useState(false);
  const [importText, setImportText] = useState('');
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    setDisplayName(session.user.displayName || session.user.username);
  }, [session.user.displayName, session.user.username]);

  const loadSettings = useCallback(async () => {
    if (!desktopMode) return;
    setSettingsBusy(true);
    setSettingsError('');
    try {
      const s = await desktop.getSettings();
      if (mountedRef.current) setSettings({ language: s.language || 'schinese', overlay: s.overlay !== false });
    } catch (err) {
      if (mountedRef.current) setSettingsError(errorMessage(err));
    } finally {
      if (mountedRef.current) setSettingsBusy(false);
    }
  }, [desktopMode]);

  const loadKeyInfo = useCallback(async () => {
    if (!desktopMode) return;
    setKeyInfo((k) => ({ ...k, loading: true }));
    try {
      const st = await desktop.authKeyStatus();
      if (mountedRef.current) {
        setKeyInfo({ loading: false, hasKey: st.hasKey, publicKey: st.publicKey, error: '' });
      }
    } catch (err) {
      if (mountedRef.current) {
        setKeyInfo({ loading: false, hasKey: false, publicKey: '', error: errorMessage(err) });
      }
    }
  }, [desktopMode]);

  useEffect(() => {
    if (!desktopMode) return;
    void loadSettings();
    void loadKeyInfo();
  }, [desktopMode, loadSettings, loadKeyInfo]);

  // ----------------------------------------------------------- display name --

  const saveDisplayName = async (e: FormEvent) => {
    e.preventDefault();
    if (nameBusy) return;
    const name = displayName.trim();
    if (!name || name.length > 64) {
      setNameError('显示名需为 1–64 个字符');
      return;
    }
    if (/[\r\n\t]/.test(displayName) || /[\u0000-\u001f\u007f]/.test(displayName)) {
      setNameError('显示名不能包含换行或控制字符');
      return;
    }
    if (name === initialName) {
      setNameError('显示名没有变化');
      return;
    }
    setNameBusy(true);
    setNameError('');
    setSyncReport(null);
    try {
      const user = await api.updateDisplayName(name);
      onUserUpdated(user);
      pushToast('success', `显示名已保存为「${user.displayName || name}」`);
      if (desktopMode) {
        try {
          const report = await desktop.syncGbeAccountName(user.displayName || name);
          if (mountedRef.current) setSyncReport(report);
          if (report.failed.length > 0) {
            pushToast(
              'warn',
              `已同步 ${report.updated.length} 个游戏的 GBE 账号名；${report.failed.length} 个失败（${report.failed.map((f) => f.gameId).join('、')}）`,
            );
          } else if (report.updated.length > 0) {
            pushToast('success', `已同步 ${report.updated.length} 个已安装游戏的 GBE 账号名`);
          }
        } catch (err) {
          pushToast('warn', `显示名已保存，但同步 GBE 账号名失败：${errorMessage(err)}`);
        }
      }
    } catch (err) {
      setNameError(errorMessage(err));
    } finally {
      if (mountedRef.current) setNameBusy(false);
    }
  };

  // -------------------------------------------------------------- desktop settings --

  const persistSettings = useCallback(
    async (next: Settings, okMessage: string) => {
      if (!desktopMode) return;
      const prev = settings;
      setSettings(next);
      setSettingsError('');
      try {
        const saved = await desktop.saveSettings(next);
        if (mountedRef.current) setSettings({ language: saved.language || 'schinese', overlay: saved.overlay !== false });
        pushToast('info', okMessage);
      } catch (err) {
        if (mountedRef.current) {
          setSettings(prev);
          setSettingsError(errorMessage(err));
        }
      }
    },
    [desktopMode, pushToast, settings],
  );

  const changeLanguage = (value: string) => {
    if (!settings) return;
    void persistSettings({ ...settings, language: value }, '语言已保存');
  };

  const changeOverlay = (checked: boolean) => {
    if (!settings) return;
    void persistSettings(
      { ...settings, overlay: checked },
      `覆盖层已${checked ? '开启（steamclient 模式）' : '关闭（regular 模式）'}，安装/修复 GBE 时生效`,
    );
  };

  // ---------------------------------------------------------------- login keys --

  const copyPublicKey = async () => {
    if (!keyInfo.publicKey) return;
    try {
      await navigator.clipboard.writeText(keyInfo.publicKey);
      setKeyNotice('公钥已复制');
      pushToast('success', '公钥已复制');
    } catch {
      setKeyError('无法访问剪贴板，请手动选择公钥文本复制');
    }
  };

  const bindKey = async () => {
    if (!keyInfo.publicKey || keyBusy) return;
    setKeyBusy('bind');
    setKeyError('');
    setKeyNotice('');
    try {
      const stored = await api.setMyPublicKey(keyInfo.publicKey);
      onUserUpdated({ ...session.user, publicKey: stored });
      setKeyNotice('已绑定到当前账号');
      pushToast('success', '公钥已绑定到账号，可用于密钥登录');
    } catch (err) {
      setKeyError(errorMessage(err));
    } finally {
      if (mountedRef.current) setKeyBusy('');
    }
  };

  const unbindKey = async () => {
    if (!session.user.publicKey || keyBusy) return;
    setKeyBusy('clear');
    setKeyError('');
    setKeyNotice('');
    try {
      await api.setMyPublicKey('');
      onUserUpdated({ ...session.user, publicKey: '' });
      setKeyNotice('已清除账号绑定的公钥');
      pushToast('success', '已清除账号绑定的公钥（密钥登录将不可用）');
    } catch (err) {
      setKeyError(errorMessage(err));
    } finally {
      if (mountedRef.current) setKeyBusy('');
    }
  };

  const generateKey = async (force: boolean) => {
    if (!desktopMode || keyBusy) return;
    setRegenOpen(false);
    setKeyBusy('generate');
    setKeyError('');
    setKeyNotice('');
    const oldPublic = keyInfo.publicKey;
    try {
      const info = await desktop.authKeyGenerate(force);
      if (mountedRef.current) setKeyInfo({ loading: false, hasKey: true, publicKey: info.publicKey, error: '' });
      // If the account was bound to this machine's previous key, bind the new one too.
      if (session.user.publicKey && session.user.publicKey === oldPublic) {
        try {
          const stored = await api.setMyPublicKey(info.publicKey);
          onUserUpdated({ ...session.user, publicKey: stored });
          setKeyNotice('已重新生成登录密钥，并绑定到当前账号');
          pushToast('success', '已重新生成登录密钥并绑定到当前账号');
          return;
        } catch (err) {
          setKeyNotice('已重新生成登录密钥；绑定到账号失败，请点击「绑定到账号」重试');
          pushToast('warn', `已重新生成登录密钥，但绑定失败：${errorMessage(err)}`);
          return;
        }
      }
      setKeyNotice('已重新生成登录密钥，请点击「绑定到账号」');
      pushToast('success', '已重新生成登录密钥');
    } catch (err) {
      setKeyError(errorMessage(err));
    } finally {
      if (mountedRef.current) setKeyBusy('');
    }
  };

  const importKey = async () => {
    if (!desktopMode || keyBusy) return;
    const text = importText.trim();
    if (!text) {
      setKeyError('请粘贴 Base64 私钥（32 字节）');
      return;
    }
    setKeyBusy('import');
    setKeyError('');
    setKeyNotice('');
    try {
      const info = await desktop.authKeyImport(text);
      if (mountedRef.current) setKeyInfo({ loading: false, hasKey: true, publicKey: info.publicKey, error: '' });
      setImportOpen(false);
      setImportText('');
      setKeyNotice('已导入登录密钥，请点击「绑定到账号」');
      pushToast('success', '已导入登录密钥');
    } catch (err) {
      setKeyError(errorMessage(err));
    } finally {
      if (mountedRef.current) setKeyBusy('');
    }
  };

  const boundKey = session.user.publicKey || '';
  const localKey = keyInfo.publicKey;
  const isBoundToLocal = !!localKey && boundKey === localKey;
  const boundElsewhere = !!boundKey && !!localKey && boundKey !== localKey;

  return (
    <div className="view settings-view">
      <div className="view-head">
        <h1>设置</h1>
      </div>

      <div className="settings-grid">
        {/* ------------------------------------------------------- display name */}
        <section className="settings-card">
          <div className="card-head">
            <IconKey width={16} height={16} />
            <h2>显示名</h2>
            <InfoTip tip={NAME_TIP} side="bottom" align="end">
              <span className="info-dot" tabIndex={0} aria-label="关于显示名">
                i
              </span>
            </InfoTip>
          </div>
          <form className="settings-form" onSubmit={saveDisplayName}>
            <Field label="显示名">
              <input
                type="text"
                value={displayName}
                onChange={(e) => setDisplayName(e.target.value)}
                maxLength={64}
                spellCheck={false}
                disabled={nameBusy}
                placeholder="显示名"
              />
            </Field>
            {nameError ? <Notice kind="error">{nameError}</Notice> : null}
            {syncReport ? (
              syncReport.failed.length > 0 ? (
                <Notice kind="warn" title="以下游戏的 GBE 账号名同步失败（可稍后重试）：">
                  <ul className="result-lines">
                    {syncReport.failed.map((f) => (
                      <li key={f.gameId}>
                        {f.gameId}：{f.error}
                      </li>
                    ))}
                  </ul>
                </Notice>
              ) : (
                <Notice kind="success">
                  {syncReport.updated.length > 0
                    ? `已同步 ${syncReport.updated.length} 个已安装游戏的 GBE 账号名`
                    : '库内没有已安装 GBE 的游戏需要同步'}
                </Notice>
              )
            ) : null}
            <div className="settings-actions">
              <button
                type="submit"
                className="btn btn-primary"
                disabled={nameBusy || displayName.trim() === initialName || displayName.trim() === ''}
              >
                {nameBusy ? '保存中…' : '保存显示名'}
              </button>
            </div>
          </form>
        </section>

        {/* ------------------------------------------------------- GBE defaults */}
        <section className="settings-card">
          <div className="card-head">
            <IconRefresh width={16} height={16} />
            <h2>游戏画面与 GBE</h2>
          </div>
          {!desktopMode ? (
            <Notice kind="warn">语言与覆盖层仅桌面客户端可用。</Notice>
          ) : (
            <div className="settings-form">
              {settingsError ? <Notice kind="error">{settingsError}</Notice> : null}
              {!settings ? (
                <Spinner label="正在读取设置…" />
              ) : (
                <>
                  <Field label="语言">
                    <select
                      value={settings.language}
                      onChange={(e) => changeLanguage(e.target.value)}
                      disabled={settingsBusy}
                    >
                      {LANGUAGES.some((l) => l.value === settings.language) ? null : (
                        <option value={settings.language}>{settings.language}</option>
                      )}
                      {LANGUAGES.map((l) => (
                        <option key={l.value} value={l.value}>
                          {l.label}
                        </option>
                      ))}
                    </select>
                  </Field>
                  <label className="checkbox-row">
                    <input
                      type="checkbox"
                      checked={settings.overlay}
                      onChange={(e) => changeOverlay(e.target.checked)}
                      disabled={settingsBusy}
                    />
                    <span>Steam 覆盖层（Shift+Tab）</span>
                    <InfoTip tip={OVERLAY_TIP} side="bottom" align="start">
                      <span className="info-dot" tabIndex={0} aria-label="关于覆盖层">
                        i
                      </span>
                    </InfoTip>
                    <Badge tone={settings.overlay ? 'ok' : 'neutral'}>{settings.overlay ? 'steamclient' : 'regular'}</Badge>
                  </label>
                </>
              )}
            </div>
          )}
        </section>

        {/* ------------------------------------------------------------ login key */}
        <section className="settings-card settings-card-wide">
          <div className="card-head">
            <IconKey width={16} height={16} />
            <h2>登录密钥</h2>
            <InfoTip tip={BIND_TIP} side="bottom" align="end">
              <span className="info-dot" tabIndex={0} aria-label="关于登录密钥">
                i
              </span>
            </InfoTip>
            <span className="card-head-right">
              {boundKey ? (
                <InfoTip tip={boundKey} side="top" align="end">
                  <Badge tone="ok">账号已绑定公钥 {keyFingerprint(boundKey)}</Badge>
                </InfoTip>
              ) : (
                <Badge tone="muted">账号未绑定公钥</Badge>
              )}
            </span>
          </div>

          {!desktopMode ? (
            <Notice kind="warn">登录密钥仅桌面客户端可用：本机密钥的生成、导入与签名都在桌面客户端内完成。</Notice>
          ) : keyInfo.error ? (
            <Notice kind="error">{keyInfo.error}</Notice>
          ) : keyInfo.loading && !keyInfo.hasKey && !localKey ? (
            <Spinner label="正在读取本机密钥…" />
          ) : (
            <div className="settings-form">
              {keyInfo.hasKey ? (
                <>
                  <div className="key-row">
                    <span className="key-row-label">本机公钥</span>
                    <InfoTip tip={localKey} side="top" align="start">
                      <code className="key-full">{localKey}</code>
                    </InfoTip>
                    <button type="button" className="btn btn-ghost btn-small" onClick={() => void copyPublicKey()}>
                      <IconCopy width={14} height={14} />
                      <span>复制公钥</span>
                    </button>
                  </div>
                  <div className="key-row">
                    <span className="key-row-label">状态</span>
                    {isBoundToLocal ? (
                      <Badge tone="ok">当前公钥已绑定到账号，可在登录页使用密钥登录</Badge>
                    ) : boundElsewhere ? (
                      <span className="key-hint">
                        账号当前绑定的是另一个公钥；点击「绑定到账号」将替换为当前本机公钥（旧公钥将无法登录）。
                      </span>
                    ) : (
                      <span className="key-hint">账号尚未绑定公钥；绑定后可在登录页使用密钥登录。</span>
                    )}
                  </div>
                </>
              ) : (
                <div className="key-row">
                  <span className="key-row-label">状态</span>
                  <span className="key-hint">本机尚未生成登录密钥；生成后把公钥绑定到账号即可使用密钥登录。</span>
                </div>
              )}

              {keyError ? <Notice kind="error">{keyError}</Notice> : null}
              {keyNotice ? <Notice kind="info">{keyNotice}</Notice> : null}

              <div className="settings-actions key-actions-row">
                {keyInfo.hasKey ? (
                  <>
                    {isBoundToLocal ? null : (
                      <button type="button" className="btn btn-primary" onClick={() => void bindKey()} disabled={keyBusy !== ''}>
                        {keyBusy === 'bind' ? '绑定中…' : '绑定到账号'}
                      </button>
                    )}
                    <button type="button" className="btn" onClick={() => setRegenOpen(true)} disabled={keyBusy !== ''}>
                      <IconRefresh width={14} height={14} />
                      <span>重新生成密钥</span>
                    </button>
                    <button type="button" className="btn btn-ghost" onClick={() => void loadKeyInfo()} disabled={keyBusy !== ''}>
                      刷新
                    </button>
                  </>
                ) : (
                  <button type="button" className="btn btn-primary" onClick={() => void generateKey(false)} disabled={keyBusy !== ''}>
                    {keyBusy === 'generate' ? '生成中…' : '生成登录密钥'}
                  </button>
                )}
                <button type="button" className="btn btn-ghost" onClick={() => setImportOpen(true)} disabled={keyBusy !== ''}>
                  导入私钥…
                </button>
                {boundKey ? (
                  <button type="button" className="btn btn-ghost" onClick={() => void unbindKey()} disabled={keyBusy !== ''}>
                    {keyBusy === 'clear' ? '清除中…' : '清除账号绑定的公钥'}
                  </button>
                ) : null}
              </div>
            </div>
          )}
        </section>
      </div>

      {regenOpen ? (
        <Modal
          title="重新生成登录密钥"
          onClose={() => setRegenOpen(false)}
          footer={
            <>
              <button type="button" className="btn" onClick={() => setRegenOpen(false)}>
                取消
              </button>
              <button type="button" className="btn btn-danger" onClick={() => void generateKey(true)}>
                重新生成
              </button>
            </>
          }
        >
          <p className="modal-text">
            将替换本机当前登录密钥（旧私钥被覆盖，无法恢复）。{isBoundToLocal ? '当前账号绑定的是本机旧公钥，重新生成后会自动绑定新公钥。' : '如账号已绑定旧公钥，重新生成后需要重新点击「绑定到账号」。'}
          </p>
        </Modal>
      ) : null}

      {importOpen ? (
        <Modal
          title="导入登录密钥"
          onClose={() => setImportOpen(false)}
          footer={
            <>
              <button type="button" className="btn" onClick={() => setImportOpen(false)}>
                取消
              </button>
              <button type="button" className="btn btn-primary" onClick={() => void importKey()} disabled={keyBusy !== ''}>
                {keyBusy === 'import' ? '导入中…' : '导入'}
              </button>
            </>
          }
        >
          <Field label="Ed25519 私钥（Base64，32 字节）">
            <textarea
              rows={3}
              value={importText}
              onChange={(e) => setImportText(e.target.value)}
              spellCheck={false}
              placeholder="粘贴 Base64 私钥"
              disabled={keyBusy !== ''}
            />
          </Field>
          {keyError ? <Notice kind="error">{keyError}</Notice> : null}
        </Modal>
      ) : null}
    </div>
  );
}
