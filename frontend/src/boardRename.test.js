import { describe, expect, it } from 'vitest';
import { planBoardRename } from './boardRename';
import { selectTierGroups, selectTodoRows } from './store/selectors';
import { DEFAULT_TIER_LABELS } from './tiers';

const CUSTOM = {
  template: '[{tag}] {category} {tier}',
  tierLabels: { S: 'L1', A: 'L2', B: 'L3', C: 'L4', D: 'L5', TODO: '(**LATER**)' },
};
const DEFAULT = { template: '{category} {tier}', tierLabels: DEFAULT_TIER_LABELS };

// The same state shape the app's selectors read.
function state(playlists, naming = CUSTOM, todoLinks = {}) {
  return {
    auth: { playlists },
    naming: { ...naming, migratingFrom: null, migratingFromTierLabels: null, todoLinks },
  };
}
const pl = (id, title, itemCount = 0) => ({ id, title, itemCount });

// What the app does after a rename: the new titles land in the playlist list.
function applyRename(playlists, changes) {
  const to = new Map(changes.map((c) => [c.id, c.to]));
  return playlists.map((p) => (to.has(p.id) ? { ...p, title: to.get(p.id) } : p));
}

const SAMPLE = [
  pl('s', '[Demo] Sample_Board L1', 1),
  pl('a', '[Demo] Sample_Board L2', 2),
  pl('b', '[Demo] Sample_Board L3', 3),
  pl('c', '[Demo] Sample_Board L4', 4),
  pl('d', '[Demo] Sample_Board L5', 5),
  pl('todo', '[Demo] Sample_Board (**LATER**)', 100),
  pl('other', '[Demo] Teapot L1', 1),
  pl('private', 'Unrelated list', 6),
];

describe('planBoardRename', () => {
  it('renames every tier and the to-do list, keeping own tokens', () => {
    const groups = selectTierGroups(state(SAMPLE));
    const { changes, error } = planBoardRename({ naming: CUSTOM, tierGroups: groups, category: 'Sample_Board', rawName: 'Sample Board' });
    expect(error).toBeNull();
    expect(changes.map((c) => [c.id, c.to])).toEqual([
      ['s', '[Demo] Sample Board L1'],
      ['a', '[Demo] Sample Board L2'],
      ['b', '[Demo] Sample Board L3'],
      ['c', '[Demo] Sample Board L4'],
      ['d', '[Demo] Sample Board L5'],
      ['todo', '[Demo] Sample Board (**LATER**)'],
    ]);
  });

  it('after the rename the board keeps the same to-do list (and its songs)', () => {
    const groups = selectTierGroups(state(SAMPLE));
    const { changes } = planBoardRename({ naming: CUSTOM, tierGroups: groups, category: 'Sample_Board', rawName: 'Sample Board' });
    const after = selectTierGroups(state(applyRename(SAMPLE, changes)));
    expect(after.Sample_Board).toBeUndefined();
    expect(after['Sample Board'].TODO).toMatchObject({ id: 'todo', itemCount: 100 });
    expect(Object.keys(after['Sample Board']).sort()).toEqual(['A', 'B', 'C', 'D', 'S', 'TODO']);
    expect(after.Teapot.S.id).toBe('other');
  });

  it('renames a hand-linked to-do list to the template shape and keeps it on the board', () => {
    const playlists = [pl('s', '[Demo] Pickle L1', 3), pl('mine', 'Pickle stuff to check', 40)];
    const links = { mine: 'Pickle' };
    const groups = selectTierGroups(state(playlists, CUSTOM, links));
    expect(groups.Pickle.TODO.id).toBe('mine');
    const { changes, error } = planBoardRename({ naming: CUSTOM, tierGroups: groups, category: 'Pickle', rawName: 'Pickle Jar' });
    expect(error).toBeNull();
    expect(changes.find((c) => c.id === 'mine').to).toBe('[Demo] Pickle Jar (**LATER**)');
    const after = selectTierGroups(state(applyRename(playlists, changes), CUSTOM, {}));
    expect(after['Pickle Jar'].TODO.id).toBe('mine');
  });

  it('squashes whitespace in the typed name', () => {
    const groups = selectTierGroups(state(SAMPLE));
    const { name } = planBoardRename({ naming: CUSTOM, tierGroups: groups, category: 'Sample_Board', rawName: '  Sample    Board ' });
    expect(name).toBe('Sample Board');
  });

  it('unchanged name is not an error and changes nothing', () => {
    const groups = selectTierGroups(state(SAMPLE));
    const r = planBoardRename({ naming: CUSTOM, tierGroups: groups, category: 'Sample_Board', rawName: 'Sample_Board' });
    expect(r.error).toBeNull();
    expect(r.changes).toEqual([]);
  });

  it('refuses an empty name', () => {
    const groups = selectTierGroups(state(SAMPLE));
    expect(planBoardRename({ naming: CUSTOM, tierGroups: groups, category: 'Sample_Board', rawName: '   ' }).error).toBe('Enter a name');
  });

  it('refuses while changes are staged', () => {
    const groups = selectTierGroups(state(SAMPLE));
    const r = planBoardRename({ naming: CUSTOM, tierGroups: groups, category: 'Sample_Board', rawName: 'X', pendingCount: 2 });
    expect(r.error).toMatch(/2 staged changes/);
    const one = planBoardRename({ naming: CUSTOM, tierGroups: groups, category: 'Sample_Board', rawName: 'X', pendingCount: 1 });
    expect(one.error).toMatch(/1 staged change first/);
  });

  it('refuses a name another board already has (normalized)', () => {
    const groups = selectTierGroups(state(SAMPLE));
    expect(planBoardRename({ naming: CUSTOM, tierGroups: groups, category: 'Sample_Board', rawName: 'teapot' }).error).toMatch(/already a board called "Teapot"/);
  });

  it('refuses a name the template would not read back', () => {
    const groups = selectTierGroups(state(SAMPLE));
    // "()" is dropped as an empty bracket pair -> "[Demo] L1": no board left.
    const r = planBoardRename({ naming: CUSTOM, tierGroups: groups, category: 'Sample_Board', rawName: '()' });
    expect(r.error).toMatch(/wouldn't be recognised/);
  });

  it('allows a name that ends in a tier name (it still reads back)', () => {
    const groups = selectTierGroups(state(SAMPLE));
    expect(planBoardRename({ naming: CUSTOM, tierGroups: groups, category: 'Sample_Board', rawName: 'Sample L1' }).error).toBeNull();
  });

  it('works with the default naming', () => {
    const playlists = [pl('1', 'Walrus S', 1), pl('2', 'Walrus A', 1), pl('3', 'Walrus TODO', 9)];
    const groups = selectTierGroups(state(playlists, DEFAULT));
    const { changes, error } = planBoardRename({ naming: DEFAULT, tierGroups: groups, category: 'Walrus', rawName: 'Walrus Club' });
    expect(error).toBeNull();
    expect(changes.map((c) => c.to)).toEqual(['Walrus Club S', 'Walrus Club A', 'Walrus Club TODO']);
    const after = selectTierGroups(state(applyRename(playlists, changes), DEFAULT));
    expect(after['Walrus Club'].TODO.id).toBe('3');
  });

  it('a board unknown to tierGroups plans nothing', () => {
    const r = planBoardRename({ naming: CUSTOM, tierGroups: {}, category: 'Nope', rawName: 'Other' });
    expect(r.plan).toEqual([]);
  });
});

describe('to-do list duplicates around a rename', () => {
  it('an empty same-named copy does not replace the real to-do list', () => {
    const playlists = [pl('empty', '[Demo] Teapot (**LATER**)', 0), pl('s', '[Demo] Teapot L1', 1), pl('real', '[Demo] Teapot (**LATER**)', 100)];
    expect(selectTierGroups(state(playlists)).Teapot.TODO.id).toBe('real');
    const rows = selectTodoRows(state(playlists));
    expect(rows.find((r) => r.playlist.id === 'empty').status).toBe('duplicate');
  });

  it('renaming onto a name that already has a to-do list keeps the bigger one', () => {
    // A stray "[Demo] New (**LATER**)" exists before "Old" is renamed to "New".
    const playlists = [pl('stray', '[Demo] New (**LATER**)', 0), pl('s', '[Demo] Old L1', 3), pl('todo', '[Demo] Old (**LATER**)', 120)];
    const groups = selectTierGroups(state(playlists));
    const { changes, error } = planBoardRename({ naming: CUSTOM, tierGroups: groups, category: 'Old', rawName: 'New' });
    expect(error).toBeNull();
    const after = selectTierGroups(state(applyRename(playlists, changes)));
    expect(after.New.TODO.id).toBe('todo');
  });
});
