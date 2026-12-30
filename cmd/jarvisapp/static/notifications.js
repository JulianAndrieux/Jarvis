// Notifications de Jarvis (ticket « Notifications : prévenir quand un long
// travail est fini »). Toutes les 15 s, la page demande à Jarvis ce qui
// s'est terminé depuis le dernier passage, et affiche une notification du
// navigateur si l'utilisateur l'a autorisée — par un clic sur le bouton de
// la page Notifications, jamais au chargement. Aucun service de push, aucun
// autre site : seulement /events/since, sur Jarvis lui-même.
(function () {
	"use strict";
	var CURSOR = "jarvis.notifCursor";
	var SEEN = "jarvis.notifSeen";
	var ON = "jarvis.notifOn";
	var PERIOD = 15000;
	// Recul du curseur : un événement enregistré juste après le passage
	// précédent n'est pas perdu ; les doublons sont écartés par identifiant
	// (y compris entre onglets).
	var BACK = 5000;
	var timer = null;

	function get(k) { try { return localStorage.getItem(k) || ""; } catch (e) { return ""; } }
	function set(k, v) { try { localStorage.setItem(k, v); } catch (e) {} }

	function seenList() {
		try { return JSON.parse(get(SEEN) || "[]"); } catch (e) { return []; }
	}

	function available() {
		return ("Notification" in window) && window.isSecureContext !== false;
	}

	function show(ev) {
		if (!available() || Notification.permission !== "granted" || !get(ON)) { return; }
		var n = new Notification(ev.title, { body: ev.body || "", tag: ev.id });
		n.onclick = function () {
			window.focus();
			if (ev.link && ev.link.charAt(0) === "/" && ev.link.charAt(1) !== "/") { location.href = ev.link; }
			n.close();
		};
	}

	function badge(unread) {
		var b = document.getElementById("notif-badge");
		if (b) { b.setAttribute("data-unread", String(unread)); }
	}

	function poll() {
		var cursor = get(CURSOR);
		fetch("/events/since" + (cursor ? "?t=" + encodeURIComponent(cursor) : ""), { credentials: "same-origin", cache: "no-store" })
			.then(function (r) {
				var ct = r.headers.get("Content-Type") || "";
				if (!r.ok || ct.indexOf("application/json") !== 0) { throw new Error("session"); }
				return r.json();
			})
			.then(function (data) {
				var seen = seenList();
				var max = 0;
				(data.events || []).forEach(function (ev) {
					var at = Date.parse(ev.at);
					if (at > max) { max = at; }
					if (seen.indexOf(ev.id) >= 0) { return; }
					seen.push(ev.id);
					show(ev);
				});
				set(SEEN, JSON.stringify(seen.slice(-100)));
				var next = max ? new Date(max - BACK) : new Date(Date.parse(data.now) - BACK);
				if (cursor && Date.parse(cursor) > next.getTime()) { next = new Date(Date.parse(cursor)); }
				set(CURSOR, next.toISOString());
				badge(data.unread || 0);
				timer = setTimeout(poll, PERIOD);
			})
			.catch(function () {
				// Session expirée ou Jarvis arrêté : on cesse de sonder.
				timer = null;
			});
	}

	function state() {
		var el = document.getElementById("notif-state");
		if (!el) { return; }
		if (!available()) {
			el.textContent = "Notifications indisponibles dans ce navigateur.";
		} else if (Notification.permission === "granted" && get(ON)) {
			el.textContent = "Activées dans ce navigateur.";
		} else if (Notification.permission === "denied") {
			el.textContent = "Refusées dans les réglages du navigateur.";
		} else {
			el.textContent = "";
		}
	}

	// Seul endroit qui demande la permission : sur un clic.
	function jarvisEnableNotifications() {
		if (!available()) { state(); return; }
		Notification.requestPermission().then(function (p) {
			set(ON, p === "granted" ? "1" : "");
			state();
		});
	}

	// Script chargé en « defer » : la page est déjà construite.
	var btn = document.getElementById("notif-enable");
	if (btn) { btn.addEventListener("click", jarvisEnableNotifications); }
	state();

	if (!timer) { poll(); }
}());
