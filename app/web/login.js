// Shows why the last sign-in didn't work.
const params = new URLSearchParams(location.search);
const msg = document.getElementById("msg");
const messages = {
  wrong: "Wrong username or password.",
  locked: `Too many wrong passwords. Try again in ${params.get("wait") || "a few"} seconds.`,
  nopassword: "No password set yet. In Termux, run: mcp-settings set-password",
};
const text = messages[params.get("e")];
if (text) {
  msg.textContent = text;
  msg.hidden = false;
}
document.getElementById(document.getElementById("username").value ? "password" : "username").focus();
