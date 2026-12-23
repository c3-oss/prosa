// Writes what CLDR says for the formats of internal/i18n, from the ICU in Node:
//   node scripts/cldr.mjs en-US pt-BR es-ES > internal/i18n/testdata/cldr.json
const day = (y, m, d, h = 0, min = 0, s = 0) => new Date(Date.UTC(y, m - 1, d, h, min, s))
const thu = day(2026, 12, 3, 15, 4, 5)
const range = [...Array(12).keys()]
const out = { cldr: process.versions.cldr, locales: {} }

for (const tag of process.argv.slice(2)) {
  const date = (options, at = thu) => new Intl.DateTimeFormat(tag, { timeZone: 'UTC', ...options }).format(at)
  const number = (value, options = {}) => new Intl.NumberFormat(tag, options).format(value)
  const compact = { notation: 'compact', maximumFractionDigits: 1 }
  const usd = { style: 'currency', currency: 'USD' }
  const week = new Intl.Locale(tag)
  const long = { month: 'long', day: 'numeric' }
  const short = { month: 'short', day: 'numeric' }
  const between = (options, a, b) => new Intl.DateTimeFormat(tag, { timeZone: 'UTC', ...options }).formatRange(a, b)
  out.locales[tag] = {
    months: range.map(m => date({ month: 'long' }, day(2026, m + 1, 1))),
    shortMonths: range.map(m => date({ month: 'short' }, day(2026, m + 1, 1))),
    days: range.slice(0, 7).map(d => date({ weekday: 'long' }, day(2026, 11, d + 1))),
    shortDays: range.slice(0, 7).map(d => date({ weekday: 'short' }, day(2026, 11, d + 1))),
    initials: range.slice(0, 7).map(d => date({ weekday: 'narrow' }, day(2026, 11, d + 1))),
    firstDay: (week.getWeekInfo?.() ?? week.weekInfo).firstDay % 7,
    dates: {
      Clock: date({ hour: 'numeric', minute: '2-digit' }),
      ClockSeconds: date({ hour: 'numeric', minute: '2-digit', second: '2-digit' }),
      Day: date(short),
      DayYear: date({ ...short, year: 'numeric' }),
      Weekday: date({ ...short, weekday: 'short' }),
      WeekdayYear: date({ ...short, weekday: 'short', year: 'numeric' }),
      LongDay: date(long),
      LongDayYear: date({ ...long, year: 'numeric' }),
      FullDay: date({ ...long, weekday: 'long' }),
      FullDayYear: date({ ...long, weekday: 'long', year: 'numeric' }),
      Month: date({ month: 'long', year: 'numeric' }),
      Stamp: date({ dateStyle: 'medium', timeStyle: 'short' })
    },
    ranges: {
      month: between({ ...long, year: 'numeric' }, thu, day(2026, 12, 9)),
      year: between({ ...short, year: 'numeric' }, day(2026, 11, 29), day(2026, 12, 9)),
      years: between({ ...short, year: 'numeric' }, day(2025, 12, 29), day(2026, 1, 4))
    },
    whole: Object.fromEntries([0, 7, 999, 1234, 12345, 1234567, -1234].map(v => [v, number(v)])),
    decimal: Object.fromEntries([0.5, 1.2, 1234.5].map(v => [v, number(v, { maximumFractionDigits: 1 })])),
    percent: Object.fromEntries([0, 0.5, 45].map(v => [v, number(v / 100, { style: 'percent', maximumFractionDigits: 1 })])),
    usd: Object.fromEntries([0, 5.71, 17436.35, -3.2].map(v => [v, number(v, usd)])),
    compact: Object.fromEntries([999, 1200, 12345, 999990, 1.3e6, 6.584e7, 1.2e9, 2.34e9, 6.58e10].map(v => [v, number(v, compact)])),
    words: Object.fromEntries([1e6, 1.2e6, 6.584e7, 1.2e9, 6.58e10].map(v => [v, number(v, { ...compact, compactDisplay: 'long' })])),
    plural: Object.fromEntries([1, 2, 5, 21].map(v => [v, new Intl.PluralRules(tag).select(v)])),
    list: new Intl.ListFormat(tag).format(['a', 'b']),
    sorted: ['zebra', 'Árvore', 'ñu', 'nube', 'arco', 'águila', 'Zé', 'ópera', 'oso'].sort(new Intl.Collator(tag).compare)
  }
}
console.log(JSON.stringify(out, null, 1))
