import { describe, expect, it } from 'vitest';
import { fireEvent, screen, waitFor } from '@testing-library/react';
import { ModalsProvider } from '@mantine/modals';
import BoardNameEditor from './BoardNameEditor';
import { makeStore, renderWithApp } from '../test/render';

const NAMING = {
  template: '[{tag}] {category} {tier}',
  tierLabels: { S: 'L1', A: 'L2', B: 'L3', C: 'L4', D: 'L5', TODO: '(**LATER**)' },
};
const pl = (id, title) => ({ id, title, itemCount: 1 });

describe('BoardNameEditor', () => {
  it('focuses the rename button in the confirm dialog, so Enter confirms', async () => {
    const store = makeStore({ playlists: [pl('s', '[Demo] Teapot L1'), pl('todo', '[Demo] Teapot (**LATER**)')], naming: NAMING });
    renderWithApp(
      <ModalsProvider>
        <BoardNameEditor category="Teapot" onRenamed={() => {}} />
      </ModalsProvider>,
      { store }
    );
    const input = screen.getByLabelText('Board name - click to rename');
    fireEvent.focus(input);
    fireEvent.change(input, { target: { value: 'Kettle' } });
    fireEvent.blur(input);
    const confirm = await screen.findByRole('button', { name: 'Rename 2 on YouTube' });
    await waitFor(() => expect(confirm).toHaveFocus());
  });
});
