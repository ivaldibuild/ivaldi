import { resource, signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { latest } from './latest';

describe('latest', () => {
  it('keeps what was read when reading again fails, until the key changes', async () => {
    const id = signal('a');
    let offline = false;
    const { data, value } = TestBed.runInInjectionContext(() => {
      const data = resource({
        params: () => id(),
        loader: async ({ params }) => {
          if (offline) {
            throw new Error('offline');
          }
          return `read ${params}`;
        },
      });
      return { data, value: latest(data, id) };
    });
    const settle = async () => {
      TestBed.tick();
      await vi.waitFor(() => expect(data.isLoading()).toBe(false));
      TestBed.tick();
    };
    await settle();
    expect(value()).toBe('read a');

    offline = true;
    data.reload();
    await settle();
    expect(data.error()).toBeDefined();
    expect(value()).toBe('read a');

    id.set('b');
    await settle();
    expect(value()).toBeNull();
  });
});
