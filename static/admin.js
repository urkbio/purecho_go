document.addEventListener('DOMContentLoaded', function () {
  const input = document.getElementById('tags');
  const suggestions = document.getElementById('tags-suggestions');
  const group = document.getElementById('tags-group');
  const pageCheckbox = document.querySelector('input[name="is_page"]');
  const slug = document.getElementById('slug');
  const content = document.getElementById('content');
  if (pageCheckbox && slug && content) {
    const updateContentRequirement = () => {
      const external = pageCheckbox.checked && /^https?:\/\//i.test(slug.value.trim());
      content.required = !external;
    };
    pageCheckbox.addEventListener('change', updateContentRequirement);
    slug.addEventListener('input', updateContentRequirement);
    updateContentRequirement();
  }
  if (!input || !suggestions) return;

  let allTags = [];
  fetch('/api/tags')
    .then((response) => response.ok ? response.json() : Promise.reject(response.status))
    .then((data) => { allTags = data.tags || []; })
    .catch((error) => console.error('获取标签失败:', error));

  input.addEventListener('input', function () {
    const value = input.value;
    const parts = value.split(',');
    const last = parts[parts.length - 1].trim().toLowerCase();
    suggestions.replaceChildren();
    if (!last) { suggestions.style.display = 'none'; return; }
    const used = parts.slice(0, -1).map((item) => item.trim());
    const matches = allTags.filter((tag) => tag.toLowerCase().includes(last) && !used.includes(tag));
    if (!matches.length) { suggestions.style.display = 'none'; return; }
    matches.forEach((tag) => {
      const item = document.createElement('div');
      item.className = 'suggestion-item';
      item.textContent = tag;
      item.addEventListener('click', function () {
        const preceding = parts.slice(0, -1).map((part) => part.trim()).filter(Boolean);
        preceding.push(tag);
        input.value = preceding.join(', ') + ', ';
        suggestions.style.display = 'none';
        input.focus();
      });
      suggestions.appendChild(item);
    });
    suggestions.style.display = 'block';
  });

  document.addEventListener('click', (event) => {
    if (event.target !== input && !suggestions.contains(event.target)) suggestions.style.display = 'none';
  });

  if (group && group.dataset.hideForPage === 'true' && pageCheckbox) {
    const toggle = () => {
      group.hidden = pageCheckbox.checked;
      input.disabled = pageCheckbox.checked;
      if (pageCheckbox.checked) suggestions.style.display = 'none';
    };
    pageCheckbox.addEventListener('change', toggle);
    toggle();
  }
});
