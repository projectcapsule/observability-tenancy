// Render architecture diagrams from locally bundled, pinned Mermaid sources.
import mermaid from 'mermaid';

mermaid.initialize({ startOnLoad: false, securityLevel: 'strict', theme: 'neutral' });
async function renderArchitecture() {
  const nodes = document.querySelectorAll('pre > code.language-mermaid');
  for (const code of nodes) {
    const diagram = document.createElement('div');
    diagram.className = 'mermaid';
    diagram.textContent = code.textContent;
    code.parentElement.replaceWith(diagram);
  }
  await mermaid.run({ querySelector: '.mermaid' });
}
if (document.readyState === 'loading') {
  document.addEventListener('DOMContentLoaded', renderArchitecture);
} else {
  renderArchitecture();
}
