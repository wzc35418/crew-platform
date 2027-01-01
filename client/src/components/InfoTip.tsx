// Custom hover tooltip (contract §8.3): shows only after the pointer has rested on the
// element for 3000 ms (TipTimer), hides immediately on mouseleave / blur. No native
// `title` attributes are used anywhere, so the browser never shows an instant tooltip.
import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';
import { TipTimer } from '../lib/infotip';

export type TipSide = 'top' | 'bottom' | 'left' | 'right';
export type TipAlign = 'center' | 'start' | 'end';

export interface InfoTipProps {
  tip: string;
  children: ReactNode;
  side?: TipSide;
  align?: TipAlign;
  className?: string;
}

export function InfoTip({ tip, children, side = 'bottom', align = 'center', className }: InfoTipProps) {
  const [open, setOpen] = useState(false);
  const timerRef = useRef<TipTimer | null>(null);
  if (!timerRef.current) timerRef.current = new TipTimer(() => setOpen(true));
  useEffect(
    () => () => {
      timerRef.current?.cancel();
    },
    [],
  );
  const enter = useCallback(() => {
    timerRef.current?.enter();
  }, []);
  const leave = useCallback(() => {
    timerRef.current?.leave();
    setOpen(false);
  }, []);
  return (
    <span
      className={`infotip${className ? ` ${className}` : ''}`}
      data-tip={tip}
      onMouseEnter={enter}
      onMouseLeave={leave}
      onFocus={enter}
      onBlur={leave}
    >
      {children}
      {open ? (
        <span role="tooltip" className={`infotip-bubble side-${side} align-${align}`}>
          {tip}
        </span>
      ) : null}
    </span>
  );
}
