import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { parseUpdateNotes, UpdateNotes } from './UpdateNotes';

describe('update notes', () => {
  it('shows compact signed notes in both surfaces with inline formatting', () => {
    const notes = '# 标题保护与恢复\n## 重要变更\n- **保留标题**：恢复 `CAS` 检查\n## 修复\n- **更新提示**：显示失败结果';
    for (const variant of ['card', 'dialog'] as const) {
      const html = renderToStaticMarkup(<UpdateNotes version="1.2.3" notes={notes} variant={variant} />);
      expect(html).toContain('标题保护与恢复');
      expect(html).toMatch(/<strong[^>]*>保留标题<\/strong>/);
      expect(html).toMatch(/<code[^>]*>CAS<\/code>/);
      expect(html.indexOf('重要变更')).toBeLessThan(html.indexOf('修复'));
    }
  });

  it('omits legacy squash metadata and empty categories', () => {
    const notes = '# 更新\r\n## 优化\r\n---------\r\nCo-authored-by: Fixture\r\n## 修复\r\n- 保留旧版说明';
    expect(parseUpdateNotes(notes)).toEqual({
      headline: '更新',
      sections: [{ title: '修复', tone: 'fixed', priority: 2, items: ['保留旧版说明'] }],
    });
  });
});
