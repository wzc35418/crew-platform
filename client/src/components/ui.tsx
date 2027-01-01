// Small shared UI primitives (hand-written CSS, no UI library).
import { useEffect, type ButtonHTMLAttributes, type ReactNode } from 'react';
import { InfoTip, type TipAlign, type TipSide } from './InfoTip';
import { IconX } from './icons';

export type NoticeKind = 'info' | 'success' | 'warn' | 'error';

export interface NoticeProps {
  kind?: NoticeKind;
  title?: string;
  onRetry?: () => void;
  retryLabel?: string;
  children?: ReactNode;
}

export function Notice({ kind = 'info', title, onRetry, retryLabel, children }: NoticeProps) {
  return (
    <div className={`notice notice-${kind}`}>
      {title ? <div className="notice-title">{title}</div> : null}
      {children ? <div className="notice-body">{children}</div> : null}
      {onRetry ? (
        <button type="button" className="btn btn-ghost btn-small" onClick={onRetry}>
          {retryLabel ?? '重试'}
        </button>
      ) : null}
    </div>
  );
}

export function Spinner({ label }: { label?: string }) {
  return (
    <div className="spinner-wrap" role="status">
      <span className="spinner" aria-hidden="true" />
      {label ? <span>{label}</span> : null}
    </div>
  );
}

export function EmptyState({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="empty-state">
      <div className="empty-title">{title}</div>
      {children ? <div className="empty-body">{children}</div> : null}
    </div>
  );
}

export interface ModalProps {
  title: string;
  onClose: () => void;
  children: ReactNode;
  footer?: ReactNode;
  wide?: boolean;
}

export function Modal({ title, onClose, children, footer, wide }: ModalProps) {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [onClose]);
  return (
    <div
      className="modal-backdrop"
      role="presentation"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className={`modal${wide ? ' modal-wide' : ''}`} role="dialog" aria-modal="true" aria-label={title}>
        <div className="modal-head">
          <h2>{title}</h2>
          <button type="button" className="icon-btn" aria-label="关闭" onClick={onClose}>
            <IconX />
          </button>
        </div>
        <div className="modal-body">{children}</div>
        {footer ? <div className="modal-foot">{footer}</div> : null}
      </div>
    </div>
  );
}

export function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <label className="field">
      <span className="field-label">{label}</span>
      {children}
    </label>
  );
}

export type BadgeTone = 'neutral' | 'accent' | 'ok' | 'warn' | 'bad' | 'danger' | 'muted';

export interface BadgeProps {
  tone?: BadgeTone;
  children: ReactNode;
  /** When present the badge explains itself after a 3 s hover. */
  tip?: string;
  tipSide?: TipSide;
  tipAlign?: TipAlign;
}

export function Badge({ tone = 'neutral', children, tip, tipSide, tipAlign }: BadgeProps) {
  const badge = <span className={`badge badge-${tone}`}>{children}</span>;
  if (!tip) return badge;
  return (
    <InfoTip tip={tip} side={tipSide ?? 'bottom'} align={tipAlign ?? 'center'}>
      {badge}
    </InfoTip>
  );
}

export interface IconButtonProps extends Omit<ButtonHTMLAttributes<HTMLButtonElement>, 'aria-label' | 'title'> {
  /** aria-label + the 3 s hover tooltip. */
  label: string;
  tone?: 'default' | 'primary' | 'danger' | 'ok';
  tipSide?: TipSide;
  tipAlign?: TipAlign;
  children: ReactNode;
}

/** Compact icon-only button; the label doubles as aria-label and delayed tooltip. */
export function IconButton({ label, tone = 'default', tipSide = 'bottom', tipAlign = 'center', children, className, onClick, ...rest }: IconButtonProps) {
  return (
    <InfoTip tip={label} side={tipSide} align={tipAlign}>
      <button
        type="button"
        className={`icon-btn tone-${tone}${className ? ` ${className}` : ''}`}
        aria-label={label}
        onClick={onClick}
        {...rest}
      >
        {children}
      </button>
    </InfoTip>
  );
}
