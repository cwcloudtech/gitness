import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router-dom";
import App from "./App";
import { loadLang, storedLang } from "./i18n";
import { language } from "./lib/preferences";
import { loadSession } from "./lib/session";
import "./styles.css";

const start = async () => {
  await Promise.all([loadLang(storedLang()).catch(() => loadLang("en")), loadSession()]);
  language.set(storedLang());
  createRoot(document.getElementById("root")!).render(
    <BrowserRouter>
      <App />
    </BrowserRouter>,
  );
};
start();
