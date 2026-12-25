const list = document.getElementById("items");
const statusLine = document.getElementById("status");
function appendTask(text) {
  const row = document.createElement("li");
  row.textContent = text;
  row.addEventListener("click", () => row.remove());
  list.appendChild(row);
}
async function loadItems() {
  statusLine.textContent = "Loading";
  try {
    const response = await fetch("/api/items");
    if (!response.ok) throw Error("load failed");
    const items = await response.json();
    list.textContent = "";
    items.forEach(appendTask);
    statusLine.textContent = "Ready";
  } catch {
    statusLine.textContent = "Retry";
  }
}
document.getElementById("add").addEventListener("submit", event => {
  event.preventDefault();
  const task = new FormData(event.currentTarget).get("task");
  if (task) appendTask(task);
});
document.getElementById("retry").addEventListener("click", loadItems);
loadItems();
