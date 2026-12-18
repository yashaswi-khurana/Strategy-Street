import {
  UNIVERSE_CLUB_GROUPS,
  UNIVERSE_SOURCE_DATE,
} from './universes.generated';

describe('universe clubs', () => {
  const clubs = UNIVERSE_CLUB_GROUPS.flatMap((group) => group.clubs);

  it('loads dated broad, sectoral and industry clubs', () => {
    expect(UNIVERSE_SOURCE_DATE).toMatch(/^\d{4}-\d{2}-\d{2}$/);
    expect(UNIVERSE_CLUB_GROUPS.map((group) => group.category)).toEqual([
      'Broad Index',
      'Sectoral Index',
      'Industry',
    ]);
    const counts = Object.fromEntries(
      clubs.map((club) => [club.id, club.symbols.length]),
    );
    expect(counts['nifty50']).toBe(50);
    expect(counts['nifty200']).toBe(200);
    expect(counts['nifty500']).toBe(500);
    expect(counts['nifty1000']).toBe(1000);
    expect(counts['industry-banking'] ?? counts['niftybank']).toBeGreaterThan(0);
    expect(new Set(clubs.map((club) => club.id)).size).toBe(clubs.length);
  });

  it('contains no empty symbols', () => {
    for (const club of clubs) {
      expect(club.symbols.every((symbol) => symbol.length > 0)).toBeTrue();
    }
  });
});
