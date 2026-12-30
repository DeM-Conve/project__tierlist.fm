import { describe, expect, it, vi } from 'vitest';
import { fireEvent, screen, waitFor } from '@testing-library/react';
import CreateTierPlaylistsModal from './CreateTierPlaylistsModal';
import { makeStore, renderWithApp } from '../test/render';
import { api } from '../api/client';

const NAMING = {
  template: '[{tag}] {category} {tier}',
  tierLabels: { S: 'L1', A: 'L2', B: 'L3', C: 'L4', D: 'L5', TODO: '(**LATER**)' },
};
const pl = (id, title, itemCount = 0) => ({ id, title, itemCount });

function open(props, playlists) {
  const store = makeStore({ playlists, naming: NAMING });
  return renderWithApp(<CreateTierPlaylistsModal opened onClose={() => {}} {...props} />, { store });
}
// The "Will create" preview lists each title that would be created.
const previewTitles = () =>
  [...document.querySelectorAll('.mantine-Alert-root .mantine-Text-root')].map((n) => n.textContent).filter((t) => t.startsWith('['));
// The own-token field (its label also names the suggestions list).
const tagInput = () => screen.getAllByLabelText('{tag}').find((n) => n.tagName === 'INPUT');

describe('CreateTierPlaylistsModal', () => {
  it('a new board creates all five tiers and its to-do list', async () => {
    open({}, [pl('x', '[Demo] Walrus L1', 3)]);
    fireEvent.change(screen.getByLabelText('Category'), { target: { value: 'Teapot' } });
    fireEvent.change(tagInput(), { target: { value: 'Demo' } });
    await waitFor(() => expect(previewTitles()).toHaveLength(6));
    expect(previewTitles()).toEqual([
      '[Demo] Teapot L1',
      '[Demo] Teapot L2',
      '[Demo] Teapot L3',
      '[Demo] Teapot L4',
      '[Demo] Teapot L5',
      '[Demo] Teapot (**LATER**)',
    ]);
  });

  it('does not create a second to-do list when one already exists for a board with no tiers yet', async () => {
    // The 100-song "[Demo] Teapot (**LATER**)" exists; Teapot has no ranked tiers.
    open({}, [pl('x', '[Demo] Walrus L1', 3), pl('todo', '[Demo] Teapot (**LATER**)', 100)]);
    fireEvent.change(screen.getByLabelText('Category'), { target: { value: 'Teapot' } });
    fireEvent.change(tagInput(), { target: { value: 'Demo' } });
    await waitFor(() => expect(previewTitles()).toHaveLength(5));
    expect(previewTitles()).not.toContain('[Demo] Teapot (**LATER**)');
    expect(screen.getByText(/\(exists\)/)).toBeInTheDocument();
  });

  it('from a board, offers only its missing tiers', async () => {
    open({ category: 'Teapot' }, [pl('s', '[Demo] Teapot L1', 1), pl('a', '[Demo] Teapot L2', 1), pl('todo', '[Demo] Teapot (**LATER**)', 9)]);
    await waitFor(() => expect(previewTitles()).toEqual(['[Demo] Teapot L3', '[Demo] Teapot L4', '[Demo] Teapot L5']));
    expect(screen.getAllByText(/\(exists\)/)).toHaveLength(3);
  });

  it('refuses a board name that already exists', async () => {
    open({}, [pl('s', '[Demo] Teapot L1', 1)]);
    fireEvent.change(screen.getByLabelText('Category'), { target: { value: 'Teapot' } });
    expect(await screen.findByText(/Teapot already exists/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Create/ })).toBeDisabled();
  });

  it('needs a value for the own token', async () => {
    open({}, []);
    fireEvent.change(screen.getByLabelText('Category'), { target: { value: 'Teapot' } });
    fireEvent.change(tagInput(), { target: { value: '' } });
    expect(await screen.findByText('Your naming template needs a value here')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Create/ })).toBeDisabled();
  });

  it('sends the previewed titles as private playlists', async () => {
    const post = vi.spyOn(api, 'post').mockResolvedValue({ data: { applied: 2, total: 2, results: [{ success: true }, { success: true }] } });
    const onCreated = vi.fn();
    open({ category: 'Teapot', onCreated }, [
      pl('s', '[Demo] Teapot L1'),
      pl('a', '[Demo] Teapot L2'),
      pl('b', '[Demo] Teapot L3'),
      pl('todo', '[Demo] Teapot (**LATER**)'),
    ]);
    const button = await screen.findByRole('button', { name: 'Create 2 playlists' });
    fireEvent.click(button);
    await waitFor(() => expect(onCreated).toHaveBeenCalledWith('Teapot'));
    expect(post).toHaveBeenCalledWith('/api/playlists/create', [
      { title: '[Demo] Teapot L4', privacyStatus: 'private' },
      { title: '[Demo] Teapot L5', privacyStatus: 'private' },
    ]);
    post.mockRestore();
  });
});
