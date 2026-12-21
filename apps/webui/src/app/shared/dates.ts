import { Pipe, PipeTransform } from '@angular/core';

// Every time the web app shows is day-first and on a 24-hour clock, in the browser's time zone,
// which it names, so times on different pages can be compared directly.

const day = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric' });
const dayAndTime = new Intl.DateTimeFormat('en-GB', {
  day: 'numeric',
  month: 'short',
  year: 'numeric',
  hour: '2-digit',
  minute: '2-digit',
  timeZoneName: 'short',
});
const dayAndTimeWithSeconds = new Intl.DateTimeFormat('en-GB', {
  day: 'numeric',
  month: 'short',
  year: 'numeric',
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  timeZoneName: 'short',
});
const timeWithSeconds = new Intl.DateTimeFormat('en-GB', {
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
});
const dayKey = new Intl.DateTimeFormat('en-CA', {
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
});

/** A date as the web app shows it, such as 6 Nov 2026. */
export function formatDay(iso: string): string {
  return day.format(new Date(iso));
}

/** A date and time as the web app shows it, such as 6 Nov 2026, 14:05 GMT. */
export function formatDayAndTime(iso: string): string {
  return dayAndTime.format(new Date(iso));
}

/**
 * A time to the second, for events close together such as a Deployment's timeline: 14:05:33, or
 * 6 Nov 2026, 14:05:33 GMT when it falls on another day than `sameDayAs`, or always without one.
 */
export function formatTime(iso: string, sameDayAs?: string): string {
  const date = new Date(iso);
  if (sameDayAs && dayKey.format(date) === dayKey.format(new Date(sameDayAs))) {
    return timeWithSeconds.format(date);
  }
  return dayAndTimeWithSeconds.format(date);
}

/** A time of day to the second, such as 14:05:33, for a log whose lines all fall close together. */
export function formatTimeOfDay(iso: string): string {
  return timeWithSeconds.format(new Date(iso));
}

/** How long passed between two times, such as 2m 05s, or null when either is missing. */
export function formatElapsed(
  from: string | null | undefined,
  to: string | null | undefined,
): string | null {
  if (!from || !to) {
    return null;
  }
  const seconds = Math.max(0, Math.round((Date.parse(to) - Date.parse(from)) / 1000));
  if (seconds < 60) {
    return `${seconds}s`;
  }
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) {
    return `${minutes}m ${String(seconds % 60).padStart(2, '0')}s`;
  }
  return `${Math.floor(minutes / 60)}h ${String(minutes % 60).padStart(2, '0')}m`;
}

/** `formatDayAndTime` in a template: `{{ at | dayAndTime }}`. */
@Pipe({ name: 'dayAndTime' })
export class DayAndTimePipe implements PipeTransform {
  transform(iso: string | null | undefined): string {
    return iso ? formatDayAndTime(iso) : '';
  }
}
