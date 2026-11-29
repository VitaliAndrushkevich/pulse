import { describe, it, expect, afterEach } from 'vitest';
import { render, cleanup } from '@testing-library/svelte';
import { createRawSnippet } from 'svelte';
import CollapsibleSection from './CollapsibleSection.svelte';

const children = createRawSnippet(() => ({ render: () => '<p>Body</p>' }));

describe('CollapsibleSection', () => {
  afterEach(() => {
    cleanup();
    history.replaceState(null, '', '/');
  });

  it('stays closed by default', () => {
    const { container } = render(CollapsibleSection, { props: { title: 'T', id: 'aws-credentials', children } });
    expect((container.querySelector('details') as HTMLDetailsElement).open).toBe(false);
  });

  it('opens when the URL hash targets its id', () => {
    history.replaceState(null, '', '/settings#aws-credentials');
    const { container } = render(CollapsibleSection, { props: { title: 'T', id: 'aws-credentials', children } });
    const details = container.querySelector('details') as HTMLDetailsElement;
    expect(details.id).toBe('aws-credentials');
    expect(details.open).toBe(true);
  });

  it('ignores a hash for another section', () => {
    history.replaceState(null, '', '/settings#other');
    const { container } = render(CollapsibleSection, { props: { title: 'T', id: 'aws-credentials', children } });
    expect((container.querySelector('details') as HTMLDetailsElement).open).toBe(false);
  });
});
