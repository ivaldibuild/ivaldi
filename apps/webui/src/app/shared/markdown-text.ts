import { NgTemplateOutlet } from '@angular/common';
import { Component, computed, input } from '@angular/core';
import { parseMarkdown } from './markdown';

/** Markdown written by a model or a person, shown without ever becoming HTML. */
@Component({
  selector: 'app-markdown-text',
  imports: [NgTemplateOutlet],
  host: { class: 'flex min-w-0 flex-col gap-3 leading-relaxed wrap-anywhere' },
  template: `
    <ng-template #inline let-parts>
      @for (part of parts; track $index) {
        @switch (part.kind) {
          @case ('code') {
            <code class="bg-muted/60 px-1 py-0.5 text-[0.9em]">{{ part.text }}</code>
          }
          @case ('strong') {
            <strong class="text-heading font-semibold">
              <ng-container *ngTemplateOutlet="inline; context: { $implicit: part.content }" />
            </strong>
          }
          @case ('link') {
            <a
              class="underline underline-offset-4"
              target="_blank"
              rel="noopener noreferrer"
              [href]="part.href"
              >{{ part.text }}</a
            >
          }
          @default {
            <span class="whitespace-pre-line">{{ part.text }}</span>
          }
        }
      }
    </ng-template>
    @for (block of blocks(); track $index) {
      @switch (block.kind) {
        @case ('code') {
          <pre
            tabindex="0"
            class="border-border bg-muted/30 overflow-x-auto border p-3 text-[13px] leading-normal"
          ><code>{{ block.text }}</code></pre>
        }
        @case ('heading') {
          <p class="text-heading font-semibold">
            <ng-container *ngTemplateOutlet="inline; context: { $implicit: block.content }" />
          </p>
        }
        @case ('quote') {
          <blockquote class="border-border text-muted-foreground border-l-2 pl-3">
            <ng-container *ngTemplateOutlet="inline; context: { $implicit: block.content }" />
          </blockquote>
        }
        @case ('list') {
          <ul class="flex flex-col gap-1.5">
            @for (item of block.items; track $index) {
              <li class="flex gap-2" [style.padding-left.rem]="item.depth * 1.25">
                @if (item.done === null) {
                  <span class="text-muted-foreground shrink-0" aria-hidden="true">{{
                    item.marker
                  }}</span>
                } @else {
                  <span class="shrink-0" aria-hidden="true">{{ item.done ? '☑' : '☐' }}</span>
                  <span class="sr-only">{{ item.done ? 'Done:' : 'To do:' }}</span>
                }
                <span class="min-w-0">
                  <ng-container *ngTemplateOutlet="inline; context: { $implicit: item.content }" />
                </span>
              </li>
            }
          </ul>
        }
        @case ('table') {
          <div class="overflow-x-auto" role="region" aria-label="Table" tabindex="0">
            <table class="border-border border text-left wrap-break-word">
              <thead class="bg-muted/30">
                <tr>
                  @for (cell of block.header; track $index) {
                    <th scope="col" class="text-heading px-3 py-2 font-semibold">
                      <ng-container *ngTemplateOutlet="inline; context: { $implicit: cell }" />
                    </th>
                  }
                </tr>
              </thead>
              <tbody>
                @for (row of block.rows; track $index) {
                  <tr class="border-border border-t align-top">
                    @for (cell of row; track $index) {
                      <td class="px-3 py-2">
                        <ng-container *ngTemplateOutlet="inline; context: { $implicit: cell }" />
                      </td>
                    }
                  </tr>
                }
              </tbody>
            </table>
          </div>
        }
        @default {
          <p>
            <ng-container *ngTemplateOutlet="inline; context: { $implicit: block.content }" />
          </p>
        }
      }
    }
  `,
})
export class MarkdownText {
  readonly text = input.required<string>();
  protected readonly blocks = computed(() => parseMarkdown(this.text()));
}
