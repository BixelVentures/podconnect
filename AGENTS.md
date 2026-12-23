# PodConnect — sådan arbejder du her

Én side. Læs kun denne fil, issuet og den kode, issuet berører.

PodConnect giver Home Assistant Spotify-musik på HomePods. To dele:

| Del | Hvor | Rolle |
|---|---|---|
| Control (HA-integration) | `custom_components/podconnect/` | Spotify Web API, `media_player`, services som PodView/PodVoice kalder |
| Speakers (add-on) | `podconnect/manager/` (Go) + go-librespot/OwnTone | Selve Spotify Connect-modtageren og lyden til HomePods |

Brugere og PodView (`BixelVentures/podvoice`) mærker alt, hvad der sker her.

## Arbejdsgang for et issue

1. Formulér brugerresultatet: "Når jeg trykker X, sker Y inden for Z ms."
2. Skriv en test, der fejler nu (`tests/ha_framework` for Control mod rigtig HA,
   `podconnect/manager/*_test.go` for Speakers).
3. Ret i det led, fejlen opstår i. Kør testen og den berørte suite. Grøn = færdig.
4. PR: hvad brugeren oplever nu, hvilken test der beviser det, hvad der ikke kunne afprøves.

## Krav til oplevelsen

- Almindelig betjening må ikke vente på en ny Spotify-poll eller afvises alene, fordi
  en poll landede imens. Næste/forrige er særskilte brugertryk, aldrig automatisk replay.
  Absolutte værdier (fx spoleposition og lydstyrke) følger seneste eksplicitte ønske.
  Konto, ejer, mål, aktuelt indhold og Speakers-rute tjekkes stadig ved afsendelse.
- Kun start af nyt indhold og flytning mellem rum bekræftes mod aktuel observation.
- Efter en kommando skal tilstanden være opdateret inden for få sekunder (ikke 10 s-poll).
- Ingen tokens, persondata eller rå payloads i logs.
- Ingen lydprøver kl. 18–08 Europe/Copenhagen; ingen installation/genstart, der kan genoptage lyd.
  Softwareprøver bruger isolerede adaptere. Fysisk accept rapporteres særskilt.

## Det gør du ikke

Status-, plan- eller evidensdokumenter; versionsbump eller release i et fejlrettelses-issue;
ændre en test, så den passer til fejlen.

## Kommandoer

```sh
python3.14 -m venv .venv && .venv/bin/pip install homeassistant==2026.8.2 hassil home-assistant-intents numpy
.venv/bin/python -B -m unittest discover -s tests/ha_framework -p 'test_*.py'
.venv/bin/python -B -m unittest discover -s tests -p 'test_*.py'
(cd podconnect/manager && go test ./...)
```

## Udgivelse (kun når det er bestilt)

Speakers: bump `podconnect/config.yaml` + linje i `CHANGELOG.md`. Se `docs/releasing.md`.
Control: bump `custom_components/podconnect/manifest.json` **og** `podconnect/config.yaml`: Control ligger i
add-on'ets image og når kun hjemmet med en ny Speakers-version.
Når kodelageret er privat, viser CI den nye version i det lille offentlige lager `BixelVentures/podconnect`
(`scripts/butik.py`). Skub aldrig kode dertil: tjek `git remote -v` først.
