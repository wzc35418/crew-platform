import { describe, expect, it } from 'vitest';
import {
  errorText,
  formatBytes,
  formatClock,
  formatDate,
  formatDateTime,
  formatDuration,
  hostOf,
  shortId,
} from './format';

describe('format helpers', () => {
  it('formatDuration renders seconds / minutes / hours', () => {
    expect(formatDuration(0)).toBe('0 秒');
    expect(formatDuration(45_000)).toBe('45 秒');
    expect(formatDuration(90_000)).toBe('1 分 30 秒');
    expect(formatDuration(3_660_000)).toBe('1 小时 1 分');
    expect(formatDuration(Number.NaN)).toBe('0 秒');
    expect(formatDuration(-5)).toBe('0 秒');
  });

  it('formatDateTime / formatDate / formatClock handle ISO strings and invalid input', () => {
    const iso = '2026-12-30T02:28:36+08:00';
    expect(formatDateTime(iso)).toMatch(/^2026-12-30 \d{2}:\d{2}$/);
    expect(formatDate(iso)).toBe('2026-12-30');
    expect(formatClock(iso)).toMatch(/^\d{2}:\d{2}$/);
    expect(formatDateTime(null)).toBe('—');
    expect(formatDateTime('')).toBe('—');
    expect(formatDateTime('garbage')).toBe('garbage');
    expect(formatDate(undefined)).toBe('—');
  });

  it('shortId keeps head and tail', () => {
    expect(shortId('12345678-90ab-cdef-1234-567890abcdef')).toBe('123456…cdef');
    expect(shortId('short')).toBe('short');
    expect(shortId('')).toBe('—');
  });

  it('hostOf extracts host:port and tolerates missing scheme', () => {
    expect(hostOf('http://127.0.0.1:8080/path')).toBe('127.0.0.1:8080');
    expect(hostOf('https://crew.example.com/')).toBe('crew.example.com');
    expect(hostOf('127.0.0.1:8080')).toBe('127.0.0.1:8080');
  });

  it('formatBytes handles common ranges', () => {
    expect(formatBytes(512)).toBe('512 B');
    expect(formatBytes(2048)).toBe('2.0 KB');
    expect(formatBytes(5 * 1024 * 1024)).toBe('5.0 MB');
    expect(formatBytes(-1)).toBe('—');
  });

  it('errorText extracts a message from anything', () => {
    expect(errorText(new Error('boom'))).toBe('boom');
    expect(errorText('plain')).toBe('plain');
    expect(errorText({ message: 'from-object' })).toBe('from-object');
    expect(errorText(42)).toBe('42');
  });
});
