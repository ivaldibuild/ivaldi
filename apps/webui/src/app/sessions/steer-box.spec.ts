import { TestBed } from '@angular/core/testing';
import { SessionsApi } from './sessions-api';
import { SteerBox } from './steer-box';

describe('SteerBox', () => {
  it('approves the plan that is shown, and sends anything written as changes', async () => {
    const api = {
      steer: vi.fn().mockResolvedValue({ id: 'ses_1' }),
      approvePlan: vi.fn().mockResolvedValue({ id: 'ses_1' }),
    };
    TestBed.configureTestingModule({ providers: [{ provide: SessionsApi, useValue: api }] });
    const fixture = TestBed.createComponent(SteerBox);
    fixture.componentRef.setInput('sessionId', 'ses_1');
    fixture.componentRef.setInput('status', 'waiting');
    fixture.componentRef.setInput('agentName', 'Crafter');
    fixture.componentRef.setInput('question', {
      id: 'qst_1',
      kind: 'plan',
      text: 'Fix it',
      choices: [],
      asked_at: '2026-12-01T10:00:00Z',
      answer_by: '2026-12-02T10:00:00Z',
    });
    await fixture.whenStable();
    const el: HTMLElement = fixture.nativeElement;
    const button = (name: string) =>
      [...el.querySelectorAll('button')].find((b) => b.textContent?.includes(name))!;

    expect(button('Ask for changes').disabled).toBe(true);
    const box = el.querySelector('textarea')!;
    box.value = 'Use less';
    box.dispatchEvent(new Event('input'));
    await fixture.whenStable();
    button('Ask for changes').click();
    await fixture.whenStable();
    expect(api.steer).toHaveBeenCalledWith('ses_1', 'Use less');
    expect(api.approvePlan).not.toHaveBeenCalled();

    button('Approve plan').click();
    await fixture.whenStable();
    expect(api.approvePlan).toHaveBeenCalledWith('ses_1', 'qst_1');
  });
});
