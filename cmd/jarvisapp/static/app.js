// app.js : tout le JavaScript des pages de Jarvis (audit SEC-02, CSP
// complète : script-src 'self', aucun script ni gestionnaire inline).
//
// Chargé dans le <head>, sans defer, juste après htmx : il pose les classes
// de repli avant l'affichage et ses écouteurs avant que le corps ne soit lu.
// Conventions :
//   - les actions passent par la délégation sur document : data-action="…",
//     data-confirm="…" (formulaire), data-autosubmit (champ), data-fallback
//     (image), data-filter-types, data-md, data-drag-folder /
//     data-drop-folder / data-drag-doc (glisser-déposer, Documents) ;
//   - ce qui s'initialise par page passe par htmx.onLoad, appelé au
//     chargement et après chaque échange htmx (marqueurs idempotents).
// Un nouveau comportement va ici, jamais dans un gabarit.
(function () {
	"use strict";

	var root = document.documentElement;

	// --- Barre latérale et rail des sections --------------------------------

	// Barre latérale repliée ou non : préférence de ce navigateur. Sur petit
	// écran (téléphone), ◫ ouvre ou ferme le tiroir, sans toucher à la
	// préférence du bureau.
	function jarvisToggleSidebar() {
		if (window.matchMedia && window.matchMedia("(max-width: 1000px)").matches) {
			document.documentElement.classList.toggle("sidebar-open");
			return;
		}
		var hidden = document.documentElement.classList.toggle("sidebar-hidden");
		try { localStorage.setItem("jarvis.sidebarHidden", hidden ? "1" : ""); } catch (e) {}
	}
	// Rail des sections (ticket « Améliorer l'ergonomie ») : replié ou non
	// sur le bureau (préférence de ce navigateur) ; sous 1000 px, ☰ ou
	// « Plus » l'ouvre en tiroir.
	function jarvisToggleNav() {
		if (window.matchMedia && window.matchMedia("(max-width: 1000px)").matches) {
			document.documentElement.classList.toggle("nav-open");
			return;
		}
		var collapsed = document.documentElement.classList.toggle("rail-collapsed");
		try { localStorage.setItem("jarvis.railCollapsed", collapsed ? "1" : ""); } catch (e) {}
	}
	try {
		if (localStorage.getItem("jarvis.sidebarHidden")) { root.classList.add("sidebar-hidden"); }
		if (localStorage.getItem("jarvis.railCollapsed")) { root.classList.add("rail-collapsed"); }
	} catch (e) {}

	// --- Fenêtre Ctrl+K / ⌘K (application seulement) ------------------------

	function jarvisQuickOpen() {
		var d = document.getElementById("quick-open");
		if (!d || d.open) return;
		d.showModal();
		var i = document.getElementById("quick-open-input");
		i.focus();
		i.select();
	}
	// !e.altKey : AltGr+K (clavier AZERTY sous Linux) se signale comme Ctrl+Alt.
	document.addEventListener("keydown", function (e) {
		if ((e.ctrlKey || e.metaKey) && !e.altKey && e.key && e.key.toLowerCase() === "k") {
			if (!document.getElementById("quick-open")) return;
			e.preventDefault();
			jarvisQuickOpen();
		}
	});

	window.jarvisToggleSidebar = jarvisToggleSidebar;
	window.jarvisToggleNav = jarvisToggleNav;
	window.jarvisQuickOpen = jarvisQuickOpen;

	// --- Diagramme du modèle de données (Admin › Modèle) --------------------

	var diagramDrag = null;
	function initDiagram(svg) {
		if (svg.jarvisDiagram) return;
		var full = svg.getAttribute("viewBox").split(" ").map(Number);
		var vb = full.slice();
		function apply() { svg.setAttribute("viewBox", vb.join(" ")); }
		function zoomAt(f, cx, cy) {
			vb[0] = cx - (cx - vb[0]) * f; vb[1] = cy - (cy - vb[1]) * f;
			vb[2] *= f; vb[3] *= f; apply();
		}
		function toSvg(e) {
			var r = svg.getBoundingClientRect();
			var s = Math.max(vb[2] / r.width, vb[3] / r.height);
			var ox = (r.width * s - vb[2]) / 2, oy = (r.height * s - vb[3]) / 2;
			return [vb[0] - ox + (e.clientX - r.left) * s, vb[1] - oy + (e.clientY - r.top) * s, s];
		}
		var state = {
			moved: false,
			zoom: function (f) { zoomAt(f, vb[0] + vb[2] / 2, vb[1] + vb[3] / 2); },
			fit: function () { vb = full.slice(); apply(); },
			move: function (e, start) {
				var p = toSvg(e);
				var dx = p[0] - start[0], dy = p[1] - start[1];
				if (Math.abs(dx) + Math.abs(dy) > 2 * p[2]) state.moved = true;
				if (state.moved) { vb[0] -= dx; vb[1] -= dy; apply(); }
			}
		};
		svg.jarvisDiagram = state;
		svg.addEventListener("wheel", function (e) {
			e.preventDefault();
			var p = toSvg(e);
			zoomAt(e.deltaY > 0 ? 1.1 : 1 / 1.1, p[0], p[1]);
		}, { passive: false });
		svg.addEventListener("mousedown", function (e) {
			diagramDrag = { svg: svg, start: toSvg(e) };
			state.moved = false;
		});
		// Un glisser ne doit pas déclencher le lien de la boîte sous la souris.
		svg.addEventListener("click", function (e) {
			if (state.moved) { e.preventDefault(); state.moved = false; }
		}, true);
	}
	window.addEventListener("mousemove", function (e) {
		if (!diagramDrag || !diagramDrag.svg.jarvisDiagram) return;
		diagramDrag.svg.jarvisDiagram.move(e, diagramDrag.start);
	});
	window.addEventListener("mouseup", function () { diagramDrag = null; });
	function diagram() {
		var svg = document.querySelector("#diagram-viewport svg");
		return svg && svg.jarvisDiagram;
	}

	// --- Actions (délégation) ------------------------------------------------

	var ACTIONS = {
		"toggle-nav": jarvisToggleNav,
		"toggle-sidebar": jarvisToggleSidebar,
		"quick-open": jarvisQuickOpen,
		"diagram-zoom-in": function () { var d = diagram(); if (d) d.zoom(1 / 1.25); },
		"diagram-zoom-out": function () { var d = diagram(); if (d) d.zoom(1.25); },
		"diagram-fit": function () { var d = diagram(); if (d) d.fit(); },
		// Un bouton dans une carte-lien (suppression d'un document) : le clic
		// ne suit pas le lien ; htmx fait la requête.
		"prevent-default": function () {}
	};

	document.addEventListener("click", function (e) {
		var t = e.target;
		if (!t || !t.closest) return;

		var act = t.closest("[data-action]");
		if (act && ACTIONS[act.getAttribute("data-action")]) {
			if (act.tagName === "A" || act.getAttribute("data-action") === "prevent-default") { e.preventDefault(); }
			ACTIONS[act.getAttribute("data-action")]();
		}

		// Fenêtre Ctrl+K : un clic sur le fond la ferme.
		if (t.id === "quick-open" && t.close) { t.close(); }

		// Onglets de la vue détail (jalon 22). Le volet est remplacé par htmx
		// (fin de traitement, relance) : la délégation survit au remplacement.
		var tab = t.closest("[data-tab]");
		if (tab) {
			var tabs = tab.closest("[data-tabs]");
			if (tabs) {
				tabs.querySelectorAll("[data-tab]").forEach(function (o) {
					o.setAttribute("aria-selected", o === tab ? "true" : "false");
				});
				tabs.querySelectorAll("[data-tab-panel]").forEach(function (p) {
					p.hidden = p.getAttribute("data-tab-panel") !== tab.getAttribute("data-tab");
				});
			}
			// Architecture : l'onglet courant survit au rechargement (ancre).
			if (tab.closest(".arch-page")) {
				history.replaceState(null, "", "#" + tab.getAttribute("data-tab"));
			}
		}

		// Éditeur de notes : barre d'outils Markdown.
		var md = t.closest("[data-md]");
		if (md) {
			var form = md.closest("form");
			var ta = form && form.querySelector("textarea");
			if (ta) {
				e.preventDefault();
				mdApply(ta, md.getAttribute("data-md"));
			}
		}
	});

	// Confirmation avant une action irréversible. En capture : avant tout
	// autre écouteur du formulaire (htmx compris), comme l'ancien onsubmit.
	document.addEventListener("submit", function (e) {
		var form = e.target;
		if (form && form.matches && form.matches("form[data-confirm]") && !window.confirm(form.getAttribute("data-confirm"))) {
			e.preventDefault();
			e.stopImmediatePropagation();
		}
	}, true);

	// Un champ qui envoie son formulaire dès qu'il change.
	document.addEventListener("change", function (e) {
		var el = e.target;
		if (el && el.matches && el.matches("[data-autosubmit]") && el.form) { el.form.submit(); }
	});

	// Classes : filtre de la liste des types.
	function filterTypes(q) {
		q = q.toLowerCase();
		document.querySelectorAll(".sidebar .pkg-group").forEach(function (g) {
			var any = false;
			g.querySelectorAll(".type-link").forEach(function (a) {
				var ok = a.dataset.name.toLowerCase().indexOf(q) >= 0;
				a.style.display = ok ? "" : "none";
				any = any || ok;
			});
			g.style.display = any ? "" : "none";
		});
	}

	document.addEventListener("input", function (e) {
		var el = e.target;
		if (!el || !el.matches) return;
		if (el.matches("input[data-filter-types]")) { filterTypes(el.value); }
		if (el.matches(".block-editor textarea")) { grow(el); }
	});

	// Miniature illisible : l'icône du format la remplace. En capture : une
	// erreur ne remonte pas, et l'image peut échouer avant htmx.onLoad.
	document.addEventListener("error", function (e) {
		var img = e.target;
		if (img && img.tagName === "IMG" && img.matches("img[data-fallback]")) {
			img.hidden = true;
			if (img.nextElementSibling) { img.nextElementSibling.hidden = false; }
		}
	}, true);

	// Boutons de la barre Markdown : le clic ne retire pas le focus du texte.
	document.addEventListener("mousedown", function (e) {
		if (e.target && e.target.closest && e.target.closest("[data-md]")) { e.preventDefault(); }
	});

	// --- Éditeur de notes ----------------------------------------------------

	var WRAP = { bold: ["**", "**"], italic: ["*", "*"], strike: ["~~", "~~"], code: ["`", "`"] };
	var LINE = { h: "## ", ul: "- ", ol: "1. ", quote: "> ", caret: "^ " };
	function grow(ta) { ta.style.height = "auto"; ta.style.height = (ta.scrollHeight + 4) + "px"; }
	function mdApply(ta, kind) {
		var s = ta.selectionStart, e = ta.selectionEnd, v = ta.value;
		if (WRAP[kind]) {
			var w = WRAP[kind];
			ta.value = v.slice(0, s) + w[0] + v.slice(s, e) + w[1] + v.slice(e);
			ta.selectionStart = s + w[0].length;
			ta.selectionEnd = e + w[0].length;
		} else if (LINE[kind]) {
			var start = v.lastIndexOf("\n", s - 1) + 1;
			ta.value = v.slice(0, start) + LINE[kind] + v.slice(start);
			ta.selectionStart = ta.selectionEnd = s + LINE[kind].length;
		}
		grow(ta);
		ta.focus();
	}
	document.addEventListener("keydown", function (ev) {
		var ta = ev.target;
		if (!ta || !ta.matches || !ta.matches(".block-editor textarea")) return;
		var mod = ev.metaKey || ev.ctrlKey;
		if (mod && (ev.key === "b" || ev.key === "i")) {
			ev.preventDefault();
			mdApply(ta, ev.key === "b" ? "bold" : "italic");
		} else if (mod && ev.key === "Enter") {
			ev.preventDefault();
			ta.form.requestSubmit();
		} else if (ev.key === "Tab") {
			ev.preventDefault();
			var s = ta.selectionStart;
			ta.value = ta.value.slice(0, s) + "  " + ta.value.slice(ta.selectionEnd);
			ta.selectionStart = ta.selectionEnd = s + 2;
		}
	});

	// --- Assistant : glisser-déposer des fichiers sur une question ---------

	function initDropForm(form) {
		if (form.dataset.dropReady) { return; }
		form.dataset.dropReady = "1";
		var input = form.querySelector('input[type="file"]');
		var names = form.querySelector(".assistant-files");
		if (!input) { return; }
		function show() {
			var list = [];
			for (var i = 0; i < input.files.length; i++) { list.push(input.files[i].name); }
			if (names) { names.textContent = list.join(", "); }
		}
		input.addEventListener("change", show);
		form.addEventListener("dragover", function (e) { e.preventDefault(); form.classList.add("dragging"); });
		form.addEventListener("dragleave", function () { form.classList.remove("dragging"); });
		form.addEventListener("drop", function (e) {
			e.preventDefault();
			form.classList.remove("dragging");
			if (e.dataTransfer && e.dataTransfer.files.length) { input.files = e.dataTransfer.files; show(); }
		});
	}

	// --- Importer -------------------------------------------------------------

	// Le nom des fichiers choisis s'affiche dans la zone de dépôt.
	function initFilePicker(input) {
		if (input.dataset.pickerReady) { return; }
		input.dataset.pickerReady = "1";
		input.addEventListener("change", function () {
			var label = document.getElementById(input.getAttribute("data-file-label"));
			if (!label) return;
			label.textContent = input.files.length === 0 ? "Aucun fichier choisi" :
				(input.files.length === 1 ? input.files[0].name : input.files.length + " fichiers choisis");
		});
	}

	// Le navigateur réduit le nom d'un fichier envoyé à son dernier composant
	// — le chemin relatif d'un fichier choisi par « webkitdirectory » serait
	// perdu. Pour chaque fichier du dossier choisi et dans le même ordre, un
	// champ caché « path » (file.webkitRelativePath) est ajouté ; le serveur
	// apparie dirfile[i] et path[i] et refuse la requête si leurs nombres
	// diffèrent.
	function initDirPaths(box) {
		if (box.dataset.pathsReady) { return; }
		var input = document.getElementById("dirfile");
		if (!input) return;
		box.dataset.pathsReady = "1";
		input.addEventListener("change", function () {
			box.textContent = "";
			for (var i = 0; i < input.files.length; i++) {
				var h = document.createElement("input");
				h.type = "hidden";
				h.name = "path";
				h.value = input.files[i].webkitRelativePath || input.files[i].name;
				box.appendChild(h);
			}
			var label = document.getElementById("dropzone-dir");
			if (label) label.textContent = input.files.length + " fichier(s) du dossier";
		});
	}

	// --- Caméras --------------------------------------------------------------

	// Une seule caméra en direct à la fois. Safari lit le direct en HLS, les
	// autres en MP4 continu.
	var apple = /^Apple/.test(navigator.vendor || "");
	function camTiles() { return Array.prototype.slice.call(document.querySelectorAll(".cam[data-cam]")); }
	function camLoad(t, file) {
		var v = t.querySelector("video");
		t.querySelector(".cam-state").textContent = "Chargement…";
		v.src = "/cameras/" + t.dataset.cam + "/" + file;
		var p = v.play();
		if (p) { p.catch(function () {}); }
	}
	function camStill(t) {
		t.classList.remove("live");
		t.querySelector("button").textContent = "Voir en direct";
		camLoad(t, "frame.mp4");
	}
	function camLive(t) {
		camTiles().forEach(function (o) { if (o !== t && o.classList.contains("live")) { camStill(o); } });
		t.classList.add("live");
		t.querySelector("button").textContent = "Arrêter";
		camLoad(t, apple ? "stream.m3u8" : "stream.mp4");
	}
	function initCamera(t) {
		if (t.dataset.camReady) { return; }
		t.dataset.camReady = "1";
		var v = t.querySelector("video"), state = t.querySelector(".cam-state");
		v.addEventListener("loadeddata", function () { state.textContent = ""; });
		v.addEventListener("error", function () { state.textContent = "Caméra indisponible"; });
		t.querySelector("button").addEventListener("click", function () {
			if (t.classList.contains("live")) { camStill(t); } else { camLive(t); }
		});
		camStill(t);
	}
	// Onglet caché : le direct s'arrête.
	document.addEventListener("visibilitychange", function () {
		if (document.hidden) { camTiles().forEach(function (t) { if (t.classList.contains("live")) { camStill(t); } }); }
	});

	// --- Documents : glisser-déposer (option « glisser-deposer ») -----------

	// Comme dans l'Explorateur Windows : un dossier (arbre, tuile) ou un
	// document se lâche sur un dossier (arbre, Racine, tuile, fil d'Ariane).
	// Tout est borné à [data-folder-dnd], que le gabarit ne pose qu'option
	// allumée : éteinte, ces écouteurs ne font rien. Le serveur refuse de
	// toute façon une boucle ou un nom déjà pris (message dans
	// #folder-message) ; ici, seulement les refus évidents.
	var dnd = null; // { kind: "folder"|"doc", id, parent|folder, li, el }
	function dndScope(el) { return el && el.closest ? el.closest("[data-folder-dnd]") : null; }
	function dndTarget(el) {
		var t = el && el.closest ? el.closest("[data-drop-folder]") : null;
		return t && dndScope(t) ? t : null;
	}
	function dndAllowed(t) {
		if (!dnd || !t) { return false; }
		var dest = t.getAttribute("data-drop-folder");
		if (dnd.kind === "folder") {
			if (dest === dnd.id || dest === dnd.parent) { return false; }
			if (dnd.li && dnd.li.contains(t)) { return false; } // un descendant, dans l'arbre
			return true;
		}
		return dest !== dnd.folder;
	}
	function dndReset() {
		document.querySelectorAll(".drop-target,.dragging-source").forEach(function (el) {
			el.classList.remove("drop-target", "dragging-source");
		});
		dnd = null;
	}
	// dndMoveDocs passe par #move-form (ses cases « ids ») : si la carte
	// attrapée n'est pas cochée, elle seule part ; sinon, toute la sélection.
	function dndMoveDocs(dest) {
		var form = document.getElementById("move-form");
		var then = form && form.querySelector("[data-move-then]");
		var sel = form && form.querySelector('select[name="folder"]');
		if (!form || !then || !sel) { return; }
		var box = dnd.el.querySelector('input[name="ids"]');
		if (!box) { return; }
		if (!box.checked) {
			document.querySelectorAll('input[form="move-form"][name="ids"]').forEach(function (b) { b.checked = false; });
			box.checked = true;
		}
		sel.value = dest;
		then.value = "stay";
		form.requestSubmit();
		then.value = ""; // htmx a lu les valeurs pendant « submit »
	}
	document.addEventListener("dragstart", function (e) {
		var el = e.target && e.target.closest ? e.target.closest("[data-drag-folder],[data-drag-doc]") : null;
		if (!el || !dndScope(el)) { return; }
		if (el.hasAttribute("data-drag-folder")) {
			dnd = { kind: "folder", id: el.getAttribute("data-drag-folder"),
				parent: el.getAttribute("data-folder-parent") || "", li: el.closest("li"), el: el };
		} else {
			dnd = { kind: "doc", id: el.getAttribute("data-drag-doc"),
				folder: el.getAttribute("data-doc-folder") || "", el: el };
		}
		e.dataTransfer.effectAllowed = "move";
		e.dataTransfer.setData("text/plain", dnd.id); // Firefox exige des données
		el.classList.add("dragging-source");
	});
	document.addEventListener("dragover", function (e) {
		var t = dndTarget(e.target);
		if (!dndAllowed(t)) { return; }
		e.preventDefault();
		e.dataTransfer.dropEffect = "move";
		t.classList.add("drop-target");
	});
	document.addEventListener("dragleave", function (e) {
		var t = dndTarget(e.target);
		if (t && !t.contains(e.relatedTarget)) { t.classList.remove("drop-target"); }
	});
	document.addEventListener("dragend", dndReset);
	document.addEventListener("drop", function (e) {
		var t = dndTarget(e.target);
		if (!dndAllowed(t)) { if (dnd) { dndReset(); } return; }
		e.preventDefault(); // pas de navigation vers le lien lâché
		var dest = t.getAttribute("data-drop-folder");
		if (dnd.kind === "folder") {
			htmx.ajax("POST", "/folders/" + encodeURIComponent(dnd.id) + "/move",
				{ target: "#folder-message", values: { parent: dest, then: "stay" } });
		} else {
			dndMoveDocs(dest);
		}
		dndReset();
	});

	// --- Initialisations par page (chargement et chaque échange htmx) -------

	function each(scope, selector, fn) {
		if (scope.matches && scope.matches(selector)) { fn(scope); }
		if (scope.querySelectorAll) { scope.querySelectorAll(selector).forEach(fn); }
	}

	htmx.onLoad(function (scope) {
		each(scope, ".block-editor textarea", grow);
		each(scope, "#diagram-viewport svg", initDiagram);
		each(scope, "form.assistant-ask[enctype]", initDropForm);
		each(scope, "input[data-file-label]", initFilePicker);
		each(scope, "[data-dir-paths]", initDirPaths);
		each(scope, ".cam[data-cam]", initCamera);
		each(scope, ".arch-page", function (page) {
			if (page.dataset.hashReady) return;
			page.dataset.hashReady = "1";
			var initial = location.hash && page.querySelector('[data-tab="' + location.hash.slice(1) + '"]');
			if (initial) initial.click();
		});
	});
})();
