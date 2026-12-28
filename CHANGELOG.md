## Speakers 0.26.151 / Control 0.10.76 — Hent højttalerlisten efter et afbrudt opslag

- Afbrydes opdateringen efter en kommando, henter næste normale statusopslag også højttalerlisten.
  Kommandoen bliver ikke gentaget.
- Loggen skelner mellem en overskredet tidsgrænse og en afbrudt netværksforbindelse ved statusopslag.

## Speakers 0.26.150 / Control 0.10.75 — Højttaleren finder selv hjem til jeres Spotify

- Har en gæst brugt højttaleren fra sin egen telefon, kan I starte musik på skærmen bagefter. Højttaleren gemmer nu
  hjemmets login, også når der kun er én konto. Spiller gæsten stadig, bliver starten på skærmen afvist.
- En start eller et tryk på en profil stopper ikke længere en gæst, der lige er begyndt, og flytter ikke gæstens musik
  til et andet rum. Svarer højttaleren ikke lige nu, bliver der ikke logget ind på den.
- Kan Spotify ikke se højttaleren efter en genstart, melder den sig igen af sig selv. Er internettet ikke klar, når
  højttaleren starter, logger den ind, når det er tilbage.
- Den konto, som højttaleren allerede er logget ind med, kan nu tilføjes. Før blev den afvist.
- Er Spotify langsom, når I starter en enkelt sang, står køen ikke længere som tom i to minutter.
  Svarer Spotify slet ikke, venter køen højst 15 sekunder og prøver så igen af sig selv.
- Genstart Home Assistant efter opdateringen: først dér får højttaleren at vide, hvilket login den skal gemme.

## Speakers 0.26.149 / Control 0.10.74 — Én Spotify er standard, og et login går ikke tabt

- En Spotify-konto er gemt i samme øjeblik, nogen har sagt ja hos Spotify. Siden må lukkes, sove eller blive genindlæst. En ekstra tur til Spotify ender ikke længere i en fejlside.
- PodView kan vælge, hvilken konto der er Standard på skærmen. De andre er gæster. Fjernes den konto, der er Standard, og tilføjes den igen, er den stadig Standard.
- Er et Spotify-login udløbet, svarer PodConnect det og siger, hvis det er. Før kunne det ligne, at profilen var optaget.

## Speakers 0.26.148 / Control 0.10.73 — Spotify-konti, der bliver gemt

- En ny Spotify-konto er gemt, så snart nogen er logget ind, også når siden lukkes eller falder i søvn undervejs. Der er intet ekstra skema bagefter: en ny konto begynder som gæst.
- Én konto, der ikke kan indlæses, tager ikke længere rummene og de andre konti med. Kun den konto bliver bedt om et nyt login.
- Lykkes vejen tilbage til hjemmets egen konto ikke, prøves der igen med længere og længere mellemrum.

## Speakers 0.26.147 / Control 0.10.72 — Fortsæt her

- Tager en af jer sin egen musik med, fx ud i bilen, holder køkkenet den sang, I forlod, og hvor langt den var nået. Et tryk på skærmen spiller den videre fra hjemmets faste Spotify. Kræver PodVoice 2.1.174.
- Hvad der spilles bagefter på den anden enhed, bliver hverken vist eller fulgt, og musikken dér bliver ikke stoppet.
- Tilbuddet forsvinder, når noget andet spiller hjemme, eller efter en halv time.
- Genstarter Home Assistant, mens den læser fra Spotify, stopper læsningen med det samme.

## Speakers 0.26.146 / Control 0.10.71 — Køen husker, hvad I har hørt

- Skærmens kø kan vise de sange, I har hørt, og en hørt sang kan vælges igen. Kræver PodVoice 2.1.173.
- Flere tryk på Forrige går længere og længere tilbage og springer aldrig frem.
- Forrige lander ikke på en sang, Spotify ikke kan afspille.
- Jeres egne sange er stadig de næste, også efter Forrige, og når I vælger en hørt sang.

## Speakers 0.26.145 / Control 0.10.70 — Jeres egne sange bliver i køen

- Sange, I selv har sat i kø, overlever et hop og spiller lige efter den sang, I valgte. De overlever også en lang pause.
- En sang, der blev sprunget over, kan vælges igen, så længe den vises.
- Forrige følger med over i den musik, Spotify selv fortsætter med. På den første sang i ny musik går Forrige til det, der spillede før.
- Skifter I sang, mens en anden persons musik er på vej, ender det ikke længere i stilhed.
- Afspil i en sangs sidste øjeblik starter musikken igen.
- Skærmen får besked, så snart køen er en anden, også når ændringen kom fra en telefon.
- Lydstyrken stopper ikke længere musik, der er på vej tilbage.

## Speakers 0.26.144 / Control 0.10.69 — Køen og lydstyrken gør, hvad I trykker

- Vælger I en ny sang i køen lige efter en anden, virker trykket med det samme. Det seneste tryk vinder, og et ældre bliver ikke sendt.
- Forrige går tilbage til den sang, I hørte sidst, også efter et hop i køen og til sange, I selv har sat i kø.
- Hurtige tryk på næste og forrige bliver taget i den rækkefølge, de kom.
- Lydstyrken virker også lige efter et sangskift. Den hører til rummet, ikke til sangen, og kun et nyere niveau afløser den.
- Et tryk, der ikke blev sendt, siges som »ikke sendt« i stedet for et svar, ingen kender.

## Speakers 0.26.143 / Control 0.10.68 — Hjemmets faste Spotify, og hvor køen kommer fra

- Hjemmets faste Spotify kan være en anden konto end den første. Køkkenets skærm får sin egen konto, og de andre er lån, der går tilbage til den.
- Køen fortæller, om en sang er sat i kø, kommer fra listen eller er foreslået af Spotify, og hvilken liste musikken spiller fra.
- Fortryder nogen en sang, mens højttaleren skifter Spotify-profil, får PodVoice det at vide. Chad siger ikke længere, at den startede.
- Speakers har den matchende Control med og lægger den selv i Home Assistant. Derefter beder en besked om én genstart. HACS er ikke længere nødvendigt.

## Speakers 0.26.142 / Control 0.10.67 — Skift Spotify-profil, og musik, der holder

- Familien kan vælge, hvis Spotify musikken spiller fra. Højttaleren husker hver persons login og går tilbage til Huset, når musikken har været stille i en halv time. Er en person i gang på sin egen telefon, startes intet, og musikken på telefonen bliver ved.
- En samtale dæmper kun højttaleren i det rum, man taler i. Chad dæmper også radioen, og Voice PE lytter igen, selv om væggen holdt rummet.
- Det seneste tryk vinder. En sang på vej kan fortrydes med pause, og et afvist tryk stopper ikke en andens sang.
- En ny radiostation overtager med det samme. Radioen stopper ikke, fordi et enkelt svar går tabt.
- Går Spotify-motoren eller radioens afspiller ned, fortsætter musikken i samme rum.
- Væggen får at vide, hvorfor musikken ikke startede eller flyttede.
- En sang fra en playliste kan fortsætte listen.
- Rum, lydstyrke og pause virker også, når Spotify-login er udløbet, eller internettet er væk. Musikken kan flyttes mellem egne højttalere, mens Spotify holder pause.
- En slukket HomePod holder ikke de andre rum tilbage, og højttalerne starter selv efter strømsvigt.
- Familiens Spotify-login kan ikke længere hentes fra højttaleren via hjemmets wifi.

## Speakers 0.26.140 / Control 0.10.66 — Musik i det valgte rum

- Speakers bevarer afspilningen i det valgte rum, når en anden, ubrugt højttaler forsvinder fra netværket. Et tab af den aktive højttaler afbryder stadig forbindelsen.
- Ved fejl i Spotifys afspillerstatus skelner Control nu mellem en gemt enhedsliste og et nyt opslag hos Spotify.

## Speakers 0.26.139 — Genoptagelse efter udfald

- Højttalerne venter på den valgte udgang efter en genstart. Mangler udgangen, sendes ingen afspilning eller stopkommando.

## Speakers 0.26.138 / Control 0.10.65 — Hurtige sangskift

- Når Spotify beder om en pause i statusopdateringerne, kan afspilleren fortsat behandle tryk. Den sender den nyeste status efter pausen.
- Næste og forrige kontrollerer ventende tryk igen ved ændret rum, konto eller forbindelse. Afbrudte kald sendes ikke videre efter ventetid. Sangskift gentages aldrig automatisk.
- Control og Speakers kan sammenholde fejl ved samme tryk med en tilfældig reference uden brugeroplysninger eller sangtitler.

## Speakers 0.26.137 — Nyt musikvalg efter skift af Spotify-session

- Når Spotify skifter session på den samme højttaler, kan Chad og PodView vælge ny musik på den eksisterende forbindelse. Speakers kontrollerer først, at den stadig tilhører det samme rum, den samme konto og den samme afspiller. Hvis det ikke kan bekræftes, bliver handlingen afvist og årsagen registreret.

## Control 0.10.64 — Se numrene på et album eller en playliste

- PodView kan hente op til 20 numre ad gangen i Spotifys rækkefølge uden at starte eller ændre afspilningen. Lokale filer, podcastepisoder og utilgængelige numre springes over.
- Læsningen bruger den valgte Spotify-konto. Visse playlister, herunder Spotifys egne redaktionelle playlister, kan være utilgængelige.

## Speakers 0.26.136 / Control 0.10.63 — Sæt et nummer i kø

- Du kan føje ét Spotify-nummer til den aktive højttalers kø. Det placeres efter de øvrige valgte numre og før resten af afspilningslisten. Musikken fortsætter uden skift af nummer, rum eller lydstyrke.
- Et rumskift, pause eller ændringer i køen kan afvise handlingen. Bekræftelsen kræver, at det nye nummer kan ses i køen. Ved et usikkert svar prøver systemet ikke igen af sig selv.

## Speakers 0.26.135 — Automatisk genopkobling ved midlertidige loginfejl

- Hvis forbindelsen svigter under login med en gemt Spotify-konto, kan Speakers prøve igen op til fire gange. Forsøgene starter ingen musik og ændrer ikke lydstyrken.
- Ved afvist login eller for mange forsøg venter højttaleren på en ny tilslutning fra Spotify. Et logudsignal fra Spotify udløser ingen ny loginrunde.

## Speakers 0.26.134 — Et afvist login afbryder ikke Spotify

- Hvis Spotify afviser et nyt login fra en telefon, beholder højttaleren sin nuværende forbindelse. Et kontoskift træder først i kraft efter godkendelse.
- Et mislykket forsøg gemmer ingen nye loginoplysninger og starter ingen musik. En allerede mistet forbindelse kræver stadig en ny, godkendt tilslutning.

## Speakers 0.26.133 / Control 0.10.62 — afbrudte forbindelser og pause

- Hvis højttaleren mister forbindelsen under en pause, kan PodView tilbyde Fortsæt i op til 30 minutter. Det kræver samme konto, nummer og højttaler, en ledig Spotify-konto og et nyt tryk. Kun nummeret og positionen bevares. Musik starter aldrig af sig selv ved denne gendannelse.
- Afspilleren skelner mellem en bekræftet pause og manglende lyddata. Rumstatus læses samlet, og afspilleren får tidligere besked ved ændringer.
- En manglende HomePod vises som utilgængelig, når rummet ellers ville se ledigt ud.

## Speakers 0.26.132 — hurtigere bekræftelse af opkobling

- Hvis OwnTone kortvarigt melder pause under opkoblingen, tjekker Speakers igen efter 250 ms. Fejlen forsvinder først, når forbindelsen er bekræftet.

## Speakers 0.26.131 / Control 0.10.61 — lydstyrke under opkobling og status efter rumskift

- Speakers venter op til otte sekunder på den valgte HomePod og den sikre startlydstyrke, når du justerer lyden i PodView under en Spotify-opkobling. Kun det seneste valg i rummet sendes videre. En pause, et rumskift eller en nyere justering i Spotify kan afbryde ventetiden. En afvist kommando meldes som en fejl.
- Speakers viser, at forbindelsen er på vej, når OwnTone melder, at lyden endnu ikke sendes til rummets HomePod. Ved rumskift starter overvågningen forfra på den nye højttaler.
- Control ignorerer forsinkede rumopdateringer, der ellers kunne gendanne den gamle afspilningsstatus og lydstyrke efter et rumskift.

## Speakers 0.26.130 — oprydningen efter en død HomePod-forbindelse kører nu faktisk

- Rettet: 0.26.128 skulle rydde op, når HomePod'en lukker forbindelsen under en lang pause, men det skete aldrig på Green (10. december 16:56). OwnTone meldte korrekt `emission=route_lost`, men managerens liste over kendte ord manglede `route_lost`, så ordet blev smidt væk, og vagthunden så aldrig den døde rute. Den næste start kl. 17:39 spillede derfor »på papiret« uden lyd i HomePod'en (`output_silent`). Det var samme fejl som kl. 14:57, hvor afspil efter en lang pause gav stilhed. Testene fra 0.26.128 gav ordet direkte til vagthunden og sprang selve læsningen over; nu læses det gennem den rigtige `/api/outputs`-parser i testen.
- Rettet: en død rute ryddes nu også, når Spotify-sessionen har forladt rummet (fx flyttet til telefonen, 17:23). Før så vagthunden kun efter den, mens en session var aktiv. Der afspilles eller genoptages intet.

## Speakers 0.26.129 — køen og pause holder, når HomePod'en melder sig om

- Rettet: Spotify spillede i Køkkenalrum, men hver læsning af rummets faste rute fik 409 (`bound-state`, 10. december 15:35; samme fejl 8. december på 0.26.123). Køen blev derfor vist uden hop (»read_only«), et tryk på en række skiftede ikke sang, og pause faldt tilbage til at stoppe motoren lokalt (`alias_conflict`). Den sandsynlige årsag: HomePod'en annoncerer sig både som AirPlay 2 og som det ældre AirPlay 1 (RAOP) under samme id. OwnTone bruger AirPlay 2-udgangen og ignorerer RAOP, men når RAOP-annonceringen forsvandt, slettede OwnTone AirPlay 2-udgangens adresser og markerede den som »ikke annonceret«, mens lyden spillede videre. Ruten blev afvist, indtil HomePod'en meldte sig igen. Nu ændrer en forsvundet annoncering kun en udgang af samme type. Forsvinder AirPlay 2-annonceringen selv, afvises ruten stadig som før. Gengivet i OwnTones egne tests.
- Synligt: OwnTone skriver én linje, når en ignoreret annoncering forsvinder (`Output '…' stopped advertising AirPlay 1; kept, it is used as AirPlay 2`), og én linje pr. ændret grund, når en læsning af den faste rute afvises (`Bound route read refused: output … reason=…`, fx `unadvertised`, `no_session`, `player_source`). Så kan årsagen ses direkte på Green næste gang.

## Speakers 0.26.128 — en HomePod, der lukker forbindelsen under en pause, kan vælges igen

- Rettet: når Køkkenalrum havde stået på pause længe, kunne HomePod'en selv lukke forbindelsen (10. december 13:10, ca. en time efter pausen; samme mønster 9. december 17:08 og 10. december 06:57). Den næste Spotify-start indlæste nummeret, men HomePod'en blev aldrig valgt. Hvert valg svarede 500, pause svarede 409 (`alias_conflict`), og PodView stod på »buffering«, indtil radioen tog højttaleren. Årsagen: OwnTone holdt stadig den gamle, færdige Spotify-start som ejer af lyden. Den ejer gjorde højttalervalg »optaget«, lod ingen ny forbindelse åbne og kunne ikke afsluttes, fordi dens forbindelse var væk (`session_changed`). Kun en ny Spotify-motor frigiver den. Gengivet i OwnTones egne tests.
- Nyt: OwnTone melder nu en sådan død rute som `emission=route_lost` og skriver én linje (`START route lost: output … has no session of its retained START`). Står rummet på pause eller i tomgang, får Spotify-motoren straks en frisk proces, så den næste start kan vælge HomePod'en. Der genoptages intet, og der startes ingen musik. Sker det, mens rummet spiller, går vagthunden direkte til den friske motor og fortsætter kun det, rummet stadig ønsker. Det samme gælder, når et højttalervalg bliver afvist (`output_unselectable`); før ventede vagthunden 18–30 s på trin, der ikke kunne hjælpe.
- Synligt: `/api/state` viser `sound_fault` `output_route_lost` eller `output_unselectable`, og `heal` tæller trinnet. Hver handling skriver én linje i loggen. Dækket af tests i Speakers og i OwnTone.

## Speakers 0.26.127 / Control 0.10.60 — Spotify starter igen i Køkkenalrum efter en genstart

- Rettet: efter 0.26.126 kunne ingen Spotify-start fra PodView spille i Køkkenalrum (10. december 11:38). Radio virkede, og loggen var tom. Med 0.26.126 starter OwnTone nu rent efter en genstart, så motorens tomgangsbevis holder for første gang efter en genstart. Speakers vælger derfor selv rummets HomePod som eneste højttaler, før starten svarer (0.26.121). HomePod'en kom tilbage med sin egen tidligere, højere lydstyrke et øjeblik efter valget, kontrollen afviste det, og starten fik 409 uden at spille. Nu sættes HomePod'en ned på startniveauet igen og læses én gang til. Før 0.26.126 kørte denne gren aldrig efter en genstart, fordi OwnTone startede i karantæne.
- Synligt: en afvist rumskift- eller startforberedelse skriver nu én linje med trinnet (`room-switch[r0]: refused stage=…`), og Control logger en fejlet rumstart (`room_start event=failed`). Før var begge tavse.

## Speakers 0.26.126 — en HomePod, der »spiller« uden lyd, bliver opdaget og rettet

- Rettet: Køkkenalrum kunne stå som »spiller« i PodView og Spotify, mens HomePod'en var tavs, og kun en genstart af tilføjelsen hjalp (8.–10. december). Årsagen var OwnTones START-spor: når en tidligere bundet start ikke kunne afsluttes (fx genstart midt i en fastlåst rute), startede OwnTone næste gang med sin lydport lukket og kun den gamle motor som ejer. Musikken blev læst og uret talte, men hver pakke blev kasseret før HomePod'en, og pause/kø svarede 409 (`alias_conflict`). Nu fjerner Speakers et START-spor, hvis motor beviseligt er lukket, før OwnTone starter, så OwnTone starter rent. Et spor, hvis motor stadig kører, og et manuelt frigivet rum røres ikke.
- Nyt: OwnTone melder nu for hver HomePod, om lyden faktisk når frem (`emission`: `open`, `gated`, `unowned`, `none`, `starting`, `failed`). Vagthunden handler på det og på 409-afvisninger fra motoren: efter 10 s bindes ruten igen, efter 18 s får Spotify-motoren en frisk proces og fortsætter samme nummer på samme sted (ved 409 eller en tabt forbindelse), efter 30 s genstartes rummets motorpar og fortsætter. Er lydporten lukket (`gated`/`unowned`), går den direkte til motorparret, fordi kun en ny OwnTone hjælper. Hvert trin højst én gang pr. 5 minutter. Hjælper intet, sættes rummet ærligt på pause. Der startes aldrig musik, der ikke allerede spillede, og hvert trin skrives som én linje i loggen.
- Nyt: OwnTone tæller nu de lydpakker, der faktisk sendes til HomePod'en (`emitted_packets`). Går uret, men står tælleren stille i 5 s, er rummet tavst, også når alt andet ser fint ud.
- Sikring: helingen følger altid rummets ønskede tilstand i det øjeblik, et trin bliver færdigt, ikke et øjebliksbillede fra fejlen. Trykker man pause, stop, skifter rum eller kilde eller starter noget nyt undervejs, vinder det: der genoptages intet, og det nye bliver ikke afbrudt. Helingen skriver aldrig selv ønsket tilstand; motorens nedlukning og den ærlige pause tæller ikke som brugerens ønske.
- Synligt: `/api/state` har nu `heal` med hændelser, trin, genoptaget, tilbageholdt, opgivet og ryddet, plus sidste trin og udfald. Hvert trin logger én linje `heal step=… outcome=…`.
- Sandt: reconcileren skriver ikke længere `out=here pcm=flowing` for en tavs HomePod, men fx `out=here!unowned pcm=dropped`, og `/api/state` viser `sound_fault`, mens lyden ikke når frem. Dækket af tests i Speakers og i OwnTone.

## Speakers 0.26.125 — køen viser, hvad der faktisk spiller bagefter

- Rettet: når der kun var få numre tilbage af en playliste eller et album (fx en kort børneplayliste), viste køen på væggen kun de 4–5 resterende numre, selv om Spotifys autoplay fortsætter bagefter (8. december). Nu følger Spotifys autoplay-numre efter de sidste numre, når der er færre end 10 tilbage, op til 20 rækker i alt. Rækkerne er præcis de numre, der spiller: når listen slutter, eller man trykker Næste på det sidste nummer, spiller den samme autoplay-station, som køen viste, i stedet for at hente en ny. Et tryk på en autoplay-række virker som før, når køen kun bestod af autoplay.
- Sikring: autoplay hentes højst én gang pr. liste og genbruges ved hvert nyt nummer og hver ny læsning, så køen ikke giver flere kald til Spotify (429). Et afslag huskes i 2 minutter. Alt er dækket af tests i Speakers og motoren.

## Speakers 0.26.124 — lydstyrken viser radioens niveau

- Rettet: mens radioen spillede i et rum, meldte rummet Spotifys hvilende lydstyrke i stedet for radioens. Skyderen på væggen sprang derfor tilbage til fx 8 %, selv om HomePod'en spillede radioen ved det niveau, man havde trukket den til, og et stationsskift så ud, som om lyden blev skruet ned (8. december, Køkkenalrum kl. 17:03). Nu melder rummet radioens eget niveau ved start, når man trækker, og efter en flytning til et andet rum. Når radioen stopper, melder rummet igen Spotifys lydstyrke.
- Sikring: et stationsskift, mens radioen spiller, beholder det niveau, man har valgt, også når det er skruet ned. Kun en kold start efter 15 minutters stilhed bruger startniveauet. Begge dele er dækket af tests.

## Speakers 0.26.123 — en start efter radio får sin faste rute

- Rettet: når radioen havde haft højttaleren, blev Spotify-motoren skiftet ud, og den næste start fra væggen spillede uden fast rute til rummet. Musikken lød, men køen kunne ikke ændres (»Køen kan ikke ændres lige nu«), og pause stoppede kun motoren lokalt (6. december, Køkkenalrum kl. 10:16). Nu starter den første afspilning på en ny motor gennem samme bundne start som et rumskift, så køen og pausen virker.
- Sikring: afviser højttaleren den bundne start, før noget er oprettet, spiller musikken som før uden fast rute, og loggen skriver én linje (`play start: bound START refused reason=…; ordinary writer`). Musikken bliver aldrig stille, fordi bindingen ikke lykkedes.

## Speakers 0.26.122 — køen og pause holder, når rummet vælges igen

- Rettet: Control vælger rummets HomePod før hver start, også når rummet allerede spiller. Spotify-motoren talte det som et ejerskifte og afviste derfor rummets kø og pause fra da af (»Køen svarer ikke lige nu«, pause faldt tilbage til at stoppe motoren lokalt). Fejlen gik ikke væk af sig selv (6. december, Køkkenalrum). Nu ændrer det intet at vælge det rum, der allerede er valgt, ligesom når Spotify-appen gør det. Et rigtigt rumskift virker som før.

## Speakers 0.26.121 — en start lyder kun i det valgte rum

- Rettet: når et rum havde spillet og var gået i ro, kunne dets HomePod forblive valgt i baggrunden. Startede man så musik i et andet rum, lød den et par sekunder i det gamle rum (3. december: Frejas værelse, da Køkkenalrum blev startet), indtil vagthunden valgte det rigtige. Nu gør Speakers rummets HomePod til den eneste valgte, før starten svarer, men kun når motoren selv bekræfter, at den ikke har nogen session at flytte. Så kan den gamle fejl med et tavst køkken (0.26.115) ikke komme igen. Svarer motoren noget andet, skrives intet, som før.

## Speakers 0.26.120 — lydstyrken følger fingeren uden efterslæb

- Rettet: når man trak i lydstyrken på væggen, stillede hvert lille skridt sig i kø bag det, der var på vej, og blev spillet bagefter. HomePod'en kom derfor for sent frem til, hvor fingeren allerede var, og hvert skridt blev meldt til Spotify (»429 Too many requests« i loggen). Nu vinder det nyeste niveau: et skridt, som et nyere har erstattet, sendes aldrig, og motoren får højst ét niveau pr. 0,3 sekund. Det sidste niveau når altid frem.

## Speakers 0.26.119 — skygge-reconcileren finder altid rummet for Spotify-appens hændelser

- Sikring: Spotify-appens play, pause og lydstyrke finder nu altid et rum. Hvis motoren ikke melder et alias, bruges motorens eget rum, samme regel som rum-broens egne logninger. Før blev hændelsen da smidt væk. I Køkkenalrum virkede det i forvejen, fordi rummet findes via sit alias. At Green viste `desired_changes` 0, skyldtes kun, at intet var startet siden genstarten. Ingen ændret adfærd: reconcileren er stadig i skygge-tilstand og sender intet.

## Speakers 0.26.118 — en skygge-reconciler logger, hvad rummet burde gøre (ingen ændret adfærd)

- Nyt: én ønsket tilstand pr. rum, `desired[rum] = {kilde: spotify|radio|none, spiller, lydstyrke, siden}`, gemt atomisk i `/data/reconcile_desired.json`. Den ændres kun af eksplicitte kommandoer, og sidste kommando vinder: `/api/room-control`, `/api/room-switch`, start af indhold (room-content commit), radioens handlinger, Spotify-appen (motorens play/pause/lydstyrke) og HomePod'ens egen lydstyrke (OwnTones volume-besked). En kilde, der starter i ét rum, spiller ikke længere i et andet (én motor, én radio). En Spotify-pause fortryder ikke en nyere radiostart. Efter 10 minutter uden afspilning går rummet tilbage til `none`.
- Reconcileren kigger på hvert rum ved hver rumændring og hvert sekund, kun fra hukommelsen: motorens tilstand, radioens tilstand, motorens PCM-bytes og et OwnTone-billede (afspiller og udgange), der kun læses igen, når OwnTone melder en ændring. Den regner det ene næste skridt ud mod reglen »ønsket spiller ⇒ kilden spiller, præcis rummets udgang er valgt på den ene OwnTone, OwnTone spiller (aldrig pause), bytes flyder (eller radioens position stiger), lydstyrken er den ønskede«.
- Skygge-tilstand: skridtet sendes **aldrig**. Hver ændring af planen logges på én linje (`reconcile[r0] want=… have=… next=… why=…`), og hver handling, som watchdog'en, rum-broen eller radioens overdragelse faktisk tager, logges i samme format (`… did=… by=watchdog|bridge|radio ok=…`), så tre dages Green-logs kan sammenlignes med én grep. Tællere står i `/api/state` under `reconcile` (`sent` er altid 0). Ny indstilling `reconcile_mode: shadow|off` (standard `shadow`).

## Speakers 0.26.117 — rummene meldes på hændelser, og intet spørger igen hvert sekund

- `/api/rooms` kan vente på næste ændring: Control sender den revision, den har (`X-Podconnect-Rooms-Revision`), og svaret kommer, så snart et rum ændrer sig, ellers tomt (204) efter 20 s. En ændring er en hændelse, motorerne allerede sender: go-librespots hændelser (play, pause, nummer, rum), OwnTones egne websocket-beskeder (`player`, `outputs`, `volume`) fra både Spotifys og radioens OwnTone, og ændringer i rooms.json. Afspilningspositionen tæller ikke som en ændring. Et almindeligt `/api/rooms` uden revision svarer som før (og med revisionen i svaret).
- Afspilningens revision (`/api/state` med `X-Podconnect-Playback-Revision`) spørger ikke længere OwnTone om HomePod'ens rute. Den læser kun motoren selv (dens hændelser og dens konto i `/status`). Et rum på pause eller midt i et rumskift svares ikke længere med 409 med det samme; ventetiden holder til næste hændelse fra motoren. Før spurgte Control igen hvert 2. sekund og fik 409 hver gang (Green 30/11: »bound-state 409« hvert 2. s). Et andet Spotify-login på højttaleren vækker ikke kontoen.
- Lappen, der skulle holde OwnTone stille under en pause (en hukommelse af afviste læsninger og »holds« under en genopretning), er fjernet. Den er ikke længere nødvendig, fordi intet spørger periodisk. En kø på pause vises som før uden rute, og OwnTone spørges ikke om ruten, så længe motoren står på pause.
- En start med en liste af numre (`play_tracks`, op til 50 numre) tilbydes ikke længere og afvises (400). En start er rummets START: ét nummer, én episode eller én kontekst. En liste startet på den måde gav en kontekst, som intet kunne følge (K4).

## Control 0.10.59 — rummene følger hændelser, et højttalervalg venter på næste hændelse, og ingen liste-start

- Rummenes `media_player` læser ikke længere Speakers hvert 2. sekund. Med Speakers 0.26.117 venter én læsning ad gangen på næste ændring og opdaterer rummet, så snart den kommer. En kommando læser stadig sin virkning med det samme (`podconnect_revision` uændret). En ældre Speakers uden revision, eller en Speakers der ikke svarer, læses som før hvert 2. sekund, indtil den sender en revision igen. Er automatiske opdateringer slået fra for kontoen, læses rummene kun på forespørgsel.
- Et højttalervalg (`move_playback`), der afvises før noget er sendt, prøves først igen, når et rum eller kontoen har ændret sig (en hændelse), og stadig højst i 8 s. Før blev det prøvet igen hvert halve sekund (Green 30/11: »flytningens tilstand blev afvist hvert sekund«). Et nyere valg afslutter et ældre med det samme.
- Tjenesten `play_from_library` (start af »Synes godt om«, mest spillede eller senest spillede som en liste af 50 numre) er fjernet, og `play_tracks` tilbydes og sendes ikke længere. Starter går kun gennem rummets START (`play_media`: ét nummer, én episode eller én kontekst). PodVoice brugte ikke tjenesten.

## Speakers 0.26.116 — Køkkenalrum spiller igen

- En start i et rum giver igen lyd. 0.26.115 valgte rummets HomePod med et almindeligt udgangsvalg i OwnTone, før Spotify spillede. Når motoren har en Native-rute (som på Green), flytter motoren selv ruten ved starten, og det ekstra valg kom uden om den: starten i Køkkenalrum blev stum (Green 30/11 16:10: »alias_conflict«, »START state rejected: move_source«, og flytningens tilstand blev afvist hvert sekund). Nu vælger Speakers kun rummet (alias), og motoren flytter ruten. En frigivet HomePod sættes som før til rummets startniveau og vælges, før motoren spiller.
- Sikkerheden fra 0.26.115 bevares: Afspil i et rum genoptager aldrig musik, der står på pause på et andet rums Native-rute (fx Frejas), og sender da intet; kommandoen fejler pænt. Uden Native-rute vælges rummets HomePod som eneste udgang først, som i 0.26.115.

## Control 0.10.58 — »Mest spillet« får et antal, og 0.10.57's start-regel udgives

- `recent_contexts` giver hver playliste, album, kunstner og podcast et `play_count`: hvor mange af kontoens seneste 50 afspillede numre der hører til den. Tallet tælles i den læsning af historikken, der allerede sker, uden flere kald til Spotify. PodViews »Mest spillet« læser det.
- Indeholder Control 0.10.57 (en start bekræfter altid rummets udgang først). Udgivelsen af 0.10.57 blev stoppet af en test, der læste kontrollernes tilstand, før læsningen efter kommandoen var færdig på en langsom CI-maskine; testen venter nu på den læsning.

## Speakers 0.26.115 — musik spiller kun i det rum, den er sendt til

- Et play, en genoptagelse eller en start, der er sendt til et rum, giver nu kun lyd i det rums HomePod. Før motoren spiller, er rummet motorens rum, rummets HomePod er den eneste valgte udgang (alle andre fravalgt, en ny udgang først sat til rummets startniveau), og valget er læst tilbage. Lykkes det ikke, spilles der intet, og kommandoen fejler (rum-kontrol svarer `409 room_output_unavailable`). Før kunne Afspil på Køkkenalrum genoptage motoren på den HomePod, den sidst havde: Green 30/11 15:08 spillede »Last Christmas« i 33 s på Frejas HomePod, indtil watchdog'en nulstillede motoren.
- Musik, der står på pause i et andet rum, flyttes med til det rum, der trykkes Afspil i (én motor), i stedet for at blive afvist. Musik, der spiller i et andet rum, tages ikke.
- Ét sted gør det for alle veje til lyd: rum-kontrollens resume, `/api/room-switch` (første halvdel af en start fra Control), `/api/play` (uden rum: kun motorens eget rum, aldrig alle rum) og watchdog'ens genoptagelse efter en nulstilling. Den særskilte forberedelse af en frigivet HomePod er erstattet af den samme vej.

## Control 0.10.57 — en start bekræfter altid rummets udgang først

- `play_media` på et rum beder altid Speakers om at gøre rummets HomePod til den eneste udgang, før Spotify spiller, også når motoren allerede er rummets. Afviser Speakers, spilles der intet, og starten fejler.

## Speakers 0.26.114 — en pause under genindlæsningen bliver ved

- Rummets kommandoer (play, pause, næste, forrige, spol, lydstyrke) udføres én ad gangen og i rækkefølge. Et play efter en lang pause, der stadig henter sangen igen, stopper ved sit næste trin, når en nyere kommando kommer. En pause trykket imens bliver derfor ikke længere overhalet af genindlæsningen, så musikken ikke starter igen efter pausen (funktionsgennemgangen 30/11 §3.3). Det gælder også watchdog'ens egen genindlæsning.

## Speakers 0.26.113 — køen vises også på pause, og play efter en lang pause melder ikke fejl

- Rummets kø vises nu, når Spotify er sat på pause. Køen er motorens egen (go-librespot: det, der spiller, og det, der kommer bagefter); OwnTones HomePod-forbindelse afgør kun, om et hop i køen kan sendes. Før blev hele køen afvist, mens rummet stod på pause (pause = OwnTone stoppet siden 0.26.111), og PodView viste »Køen kunne ikke hentes« (Green 30/11 09:18, `room_queue_state … output_room_queue_unavailable status=409`). Nu svarer Speakers med køen uden rute og uden hop (`route: null`, `actions: []`), og et hop kræver stadig den fulde rute.
- Play efter en lang pause svarer nu inden for 2,5 s, også når sangen hentes igen; resten af genindlæsningen fortsætter i baggrunden med samme ærlighed. Før svarede Speakers efter 4 s, Control gav op samtidig, og Home Assistant meldte 500, selv om musikken spillede bagefter (Green 30/11 09:19).
- Genindlæsningen er hurtigere: springet til pausepositionen sendes, når motoren melder sangen, og læses kun tilbage kort før play (før: op til tre forsøg à 1 s). Positionen kontrolleres stadig efter play.
- Under hele play-forløbet spørges OwnTone ikke om HomePod'ens forbindelse, heller ikke når motoren allerede spiller, så der kommer ingen »409 bound-state«-linjer under en genindlæsning (Green 30/11 09:19: tre).

## Control 0.10.56 — køen på pause, play uden falsk fejl, og højttalervalg der ikke afvises

- Køen læses også, når Speakers viser den uden rute (på pause eller under en genindlæsning): rækkerne vises, et hop tilbydes ikke, før rummet spiller.
- Kommandoer til et rum (play, pause, …) må tage op til 10 s i stedet for 4 s, så play efter en lang pause ikke længere meldes som fejl (500), mens Speakers heler.
- Et højttalervalg (`move_playback`), der afvises, før noget er sendt (en start, en genindlæsning eller et køvalg er i gang, eller en læsning lander imens), prøves igen i op til 8 s i stedet for at blive afvist. Det seneste valg vinder: et ældre valg opgives, når et nyere kommer. Et valg efter en mulig effekt gentages aldrig, og et valg til en udskiftet konto-ejer afvises stadig.

## Speakers 0.26.112 — et stop skriver ikke længere fejl i loggen, og play efter en lang pause fortsætter samme sted

- En pause fra PodView, mens Spotify-motoren ejer HomePod'ens afspilning, giver ikke længere »web: Error stopping playback« i loggen (Green 30/11: fire gange pr. tjek). Pausens ekstra stop af OwnTone (0.26.111) og radioens stop af Spotifys OwnTone (0.26.110) blev afvist med en fejl (500), selv om rummet allerede var sat på pause af motoren. Nu er OwnTones stop idempotent ligesom pausen (0.26.108): er afspilningen ejet af motoren, svarer OwnTone »udført« (204) uden en linje i loggen, og en allerede stoppet afspilning er stadig et gyldigt svar. En reel fejl i OwnTones stop logges og meldes stadig (500).
- Radioens skifte skriver kun »Spotify's OwnTone stopped«, når OwnTone faktisk står stoppet bagefter.
- Play efter en lang pause fortsætter nu der, hvor sangen blev sat på pause (inden for 1 s), og ikke fra starten. Når sangen hentes igen (0.26.111), indlæser motoren den ved 0 s og svarer »ok« på et spring, også når springet ikke blev til noget (Green 30/11 08:41: »Hey Mor« startede forfra i stedet for ved 37 s efter 31 minutters pause). Speakers læser nu positionen tilbage før og efter play og springer igen, til motoren melder den rigtige position.
- Mens sangen hentes igen, spørges OwnTone ikke om HomePod'ens forbindelse, så OwnTone skriver ikke længere en »409 bound-state«-linje i loggen under en genindlæsning.

## Control 0.10.55 — rummet siger, hvilken kommando dets tilstand er læst efter

- Hvert rum har nu `podconnect_revision`: en tæller, der vokser for hver læsning af rummet, der er begyndt, efter Speakers har svaret på en kommando til rummet (pause, play, næste, forrige, spol, lydstyrke, start). En læsning, der allerede var undervejs, beholder den gamle tæller, også når den lander efter kommandoen. PodView bruger den til at holde pauseknappen på Afspil, indtil højttaleren melder en tilstand fra efter trykket, uden at sammenligne væggens ur med Home Assistants. En afvist kommando tæller ikke.

## Speakers 0.26.111 — play efter en lang pause giver lyd igen

- Play efter en pause giver nu lyd, uanset hvor længe pausen varede, eller en ærlig fejl. Før blev en sang, der havde været sat på pause i 54 minutter, »genoptaget« uden lyd: motoren fortsatte sin gamle strøm, OwnTone blev startet på et tomt rør og gik straks i stå igen, og rummet viste spiller, mens der var stille (Green 29/11 18:27, »Ain't No Mountain High Enough«).
- En pause stopper nu OwnTone i stedet for at lade den hænge på pause på Spotify-røret, så næste play starter rent med en frisk AirPlay-forbindelse.
- Ved play måler Speakers, om motoren faktisk sender lyd. Efter en pause på 10 minutter eller mere, eller hvis der ikke kommer lyd lige efter play, hentes sangen igen samme sted i sangen (samme playliste eller album), og først derefter startes HomePod'en. Kommer der stadig ingen lyd, sættes rummet på pause, tryk melder fejl, og `/api/state` siger `recovery.state: "stopped"`. Aldrig mere tavst »spiller«.
- Watchdog'en gør det samme under afspilning: spiller motoren, men når lyden ikke ud i 5 s, hentes sangen igen samme sted, én gang. Heles rummet ikke, og en nulstilling ikke må køre igen endnu, sættes rummet ærligt på pause.
- Under en pause spørges OwnTone ikke længere om rummets transport hvert 2. sekund: når svaret er »optaget« (409) for en uændret pause, spørges der først igen, når afspilningen ændrer sig. Loggen får én linje pr. ændring i stedet for en hvert 2. sekund, og køens læsning skriver ikke længere en afvisning hvert 30. sekund.

## Speakers 0.26.110 — radioen spiller igen på Spotifys højttaler

- Radio startet i et rum, hvor Spotify lige spillede, spiller nu igen. 0.26.109 genstartede Spotifys OwnTone sammen med go-librespot, når radioen tog højttaleren, og genstarten midt i radioens start fik radioen til at give op (Green 29/11 17:14: »context deadline exceeded«, ingen lyd, og den efterfølgende pause fra Home Assistant gav 500). Nu genstartes kun go-librespot; Spotifys OwnTone genstartes aldrig af en radiostart.
- Spotify starter stadig med lyd efter radioen, uden genstart: Spotifys OwnTone stoppes rent, når radioen tager højttaleren, så den næste Spotify-session starter den selv. Hænger den alligevel på pause, genoptages den, når Spotify overtager fra radioen, og ellers 1,5 s efter Spotify begynder at spille, i stedet for først efter ~12 s via watchdog'en. Watchdog'ens genoptagelse og musikken efter en nulstilling (0.26.109) er uændrede.

## Speakers 0.26.109 — Spotify spiller igen efter radioen, og en nulstilling tager ikke musikken

- Spotify starter nu med lyd efter radio i samme rum, både når radioen er stoppet først, og når Spotify overtager direkte. Når radioen tog HomePod'en, mistede Spotifys OwnTone sin AirPlay-forbindelse og blev hængende på pause med Spotify-røret som aktuelt nummer; den næste Spotify-session blev derfor aldrig startet, og OwnTone svarede 409 på `bound-state` hvert 2. sekund (Green 29/11 16:09, »Last Christmas« uden lyd). Radioens start giver nu Spotify et helt frisk motorpar (go-librespot og Spotifys OwnTone), så den næste start er en ren koldstart.
- Watchdog'en heler en OwnTone, der hænger på pause, mens Spotify spiller: efter ~10 s vælger den HomePod'en igen og genstarter OwnTones afspilning, så de fleste tilfælde heles uden nulstilling. Før valgte den kun HomePod'en, og det ændrede intet.
- Må watchdog'en alligevel nulstille rummets motorer, fortsætter den samme musik bagefter: samme rum, samme playliste eller album, samme sang og samme sted i sangen. Kan det ikke lade sig gøre, stoppes rummet, og `/api/state` melder `recovery.state: "stopped"`, så panelet kan vise det ærligt (`"resumed"`, når musikken fortsatte). Loggen nævner kun udfaldet, aldrig sang eller konto.

## Speakers 0.26.108 — en pause skriver slet intet i loggen

- En pause fra PodView, mens musikken spiller gennem Spotify-motorens egen start, giver nu ingen linje i loggen. 0.26.107 svarede »optaget« (409), og OwnTones web-lag skrev stadig »JSON api request failed with error code 409« for hver pause (Green 29/11). Rummet er allerede sat på pause af motoren, så OwnTone svarer nu »udført« (204) ligesom ved en allerede stoppet afspilning. En reel fejl i OwnTones pause logges og meldes stadig som før.

## Speakers 0.26.107 — en pause giver ikke længere fejl i loggen

- En pause fra PodView logger ikke længere »web: Error pausing playback«. Når musikken spiller gennem Spotify-motorens egen start, ejer motoren HomePod'ens afspilning: OwnTone melder stadig »spiller« efter motorens pause og afviste derfor Speakers' ekstra pause som en fejl (500), selv om rummet var sat på pause (Green 29/11, også efter 0.26.106). Nu svarer OwnTone »optaget« (409) uden fejl i loggen, og Speakers regner det som det forventede svar: motorens pause afgør, og `/api/stop` melder ikke længere fejl af den grund.
- En pause af en OwnTone, der allerede er stoppet, er nu et gyldigt svar (204) i stedet for en fejl. En reel fejl i OwnTones pause logges og meldes som før.

## Speakers 0.26.106 — den lydstyrke, I sidst valgte, gælder

- En lydstyrke sat på et stille rum er nu rummets lydstyrke ved næste start, også inden for de 15 minutter, hvor rummet ellers beholder den lydstyrke, det sidst spillede med (stadig højst 35 %). Før kunne en start komme op på familiens tidligere niveau, selv om rummet lige var sat lavere.
- Når Speakers vælger et rums HomePod igen under afspilning (watchdog'en), bliver den aldrig højere end rummets lydstyrke: kommer HomePod'en tilbage på sit eget tidligere, højere niveau, sættes den ned igen med det samme (Green 29/11: 8 % blev til 19 % 1,3 s efter et genvalg).
- En pause sender kun OwnTones egen pause, mens OwnTone stadig spiller HomePod'en. Er HomePod'en allerede stille (motorens egen pause har sat den på pause, eller OwnTone er stoppet), sendes intet, så loggen ikke længere får »web: Error pausing playback« ved en almindelig pause.

## Control 0.10.54 — ingen advarsel, når Speakers siger »ikke lige nu« til en kø-række

- Når Speakers afviser at forberede et tryk på en kø-række (fx fordi rummet samtidig sættes på pause), logges det nu som information, ikke som advarsel i Home Assistants log. Forberedelsen har ingen virkning, Speakers logger selv sin grund, og PodVoice forbereder igen eller viser, at rækken ikke blev spillet.

## Speakers 0.26.105 — lydstyrken holder, så længe I lytter

- Startlydstyrken på 35 % gælder nu kun, når et rum starter efter mindst 15 minutters stilhed. Skifter I sang, playliste eller radiokanal, mens der lyttes (eller under 15 minutter efter stop), beholder rummet den lydstyrke, I har valgt. Før skruede hver start ned til 35 %, også et kanalskift midt i radioen.
- Når et rum har været stille i 15 minutter, sætter Speakers rummets HomePod tilbage til 35 % (aldrig op, aldrig mens der spilles), så næste start efter en pause er stille igen. Efter en genstart af add-on'et regnes alle rum som stille.
- En start spiller aldrig over kalderens loft (`max_volume`): ligger rummet højere, starter den på loftet. Den afvises aldrig på grund af lydstyrken.

## Control 0.10.53 — en start beholder rummets lydstyrke

- En start (PodView, køen, Find musik, `play_media`) accepterer nu rummets egen lydstyrke op til 100 % fra Speakers 0.26.105 i stedet for højst 35 %, og forventer, at Speakers starter på `min(rummets lydstyrke, max_volume)`. Brug den sammen med Speakers 0.26.105.

## Control 0.10.52 — én fast Spotify-kvote, og køen virker, mens Spotify siger vent

- Alle kald til Spotifys Web API går nu gennem én fælles kvote pr. konto: 30 kald i minuttet i jævn takt og højst 30 i et ryk, langt under Spotifys egen grænse. Baggrundslæsninger (afspilning, enheder, kølabels) lader altid de sidste 10 stå til tryk (afspil, søg, Find musik); er der ikke plads, sendes intet, og den sidste tilstand bliver stående. To ens læsninger på samme tid bliver til ét kald.
- Mens musik spiller på PodConnects egen højttaler, læses Spotify hvert 10. sekund (Speakers melder selv ændringer), på en anden enhed hvert 5. sekund (før hvert 3.). Enhedslisten læses højst én gang i minuttet og efter et tryk. Når et rums musik skifter, læses kontoen højst én gang pr. 5 sekunder, aldrig én gang pr. ændring. Målt i en 10-minutters prøve med kø-siden åben: ca. 10 kald i minuttet (før ca. 45).
- Spotifys »vent« (Retry-After) huskes nu også hen over en genstart af Home Assistant: intet kald før tidspunktet. Før kaldte en genstart midt i en pause straks igen og fik timer oveni (Green 29/11: 8395 s, så 7229 s).
- Rummets kø kommer fra Speakers alene, når kontoens Spotify-tilstand ikke er til at få (rate limit, for gammel, eller ikke fanget op efter en start): `get_room_queue_controls` viser kø-rækkerne, og et tryk på en række forberedes og udføres med Speakers' egne værn. Ny læsetjeneste `get_room_queue_binding` siger, hvor kontoens musik spiller ifølge Speakers (motor, rum, HomePod) uden Web API. Web API-læsningen af kontoens kø bruges kun til at sætte navne på rækker, højst hvert 30. sekund pr. nummer.

## Control 0.10.51 — køen og tidslinjen følger rummet med det samme

- Når musikken i et rum skifter (en start, et nyt nummer, pause eller stop), læser PodConnect nu straks kontoens Spotify-tilstand. Før kunne der gå op til 10 s efter en start, og imens blev hver kø-læsning afvist, så PodView viste en tom kø og »Afspilning ikke bekræftet«, selv om musikken spillede.
- Rummets position i Home Assistant (`media_position` og `media_position_updated_at`) flytter sig kun, når den reelt springer (spol, nyt nummer, pause). Før blev den sat på ny ved hver læsning hvert 2. sekund, lidt bagud, så tidslinjen i PodView stod stille hvert andet sekund.
- Ny kontrakttest: de svar, PodVoice læser køen fra, ligger i `tests/fixtures/podvoice_queue_contract.json` (samme fil i PodVoice).

## Speakers 0.26.104 — Spotify i Køkkenalrum kan ikke længere sidde fast uden lyd

- En overførsel fra Spotify-appen spiller nu altid det overførte nummer. Før blev den afvist ("could not find track"), når nummeret ikke fandtes i den medsendte sammenhæng, eller sammenhængen ikke kunne slås op (fx den `spotify:webapi:`-kø, som et tryk i PodViews kø efterlod). Nu spilles nummeret med overførslens egen kø, og den ubrugelige sammenhæng droppes. Shuffle slås fra for netop den afspilning i stedet for at afvise.
- Når et album, en playliste eller en kø slutter, og Spotify afviser at lave en radiostation ud fra sammenhængen (400 for `spotify:webapi:`), laves stationen nu ud fra det sidst spillede nummer. Før stoppede musikken, kilden løb tør, og højttaleren blev hængende som optaget.
- Ny vagt i Speakers: mens Spotify spiller i et rum, tjekkes hvert 2. sekund, at rummets HomePod er valgt, at lyden faktisk løber, og at højttaleren ikke bliver ved med at svare "optaget" (409). Er HomePod'en fravalgt i over 2 s (fx efter at radioen gav højttaleren tilbage til Spotify), vælges den igen ved startlydstyrke. Efter 10 s vælges og bindes rummet igen, og efter 30 s genstartes rummets motorer (go-librespot og OwnTone), højst én gang hvert 5. minut. Hver handling står på én linje i loggen (`watchdog[r0]: …`). Vagten starter aldrig lyd, når intet spillede.
- Et tryk på et nummer i køen venter nu kort på en samtidig kø-læsning i stedet for straks at svare "optaget", og en ny start fjerner altid en ubrugt køforberedelse, så seneste tryk vinder.

## Control 0.10.50 — familiens højttalerregler gælder, uanset hvem der styrer

- Rummenes musiktilladelser, lydstyrkeloft og "en anden Spotify-konto spiller her"-værnet håndhæves nu af PodConnect selv. Før gjaldt de kun, når PodVoice sendte kaldet; PodView-panelet i Home Assistant, automationer, andre dashboards og stemmens almindelige Home Assistant-kald (fx "skru op") gik udenom.
- Det gælder alle skriveveje: rummets og højttalerens afspiller i Home Assistant (afspil, pause, næste/forrige, spol, `volume_set`, `volume_up`/`volume_down`, `play_media`, bibliotek), PodConnects styretjenester (rumafspilning, rumlydstyrke, kø, valgt indhold, flyt) og `move_playback`.
- Reglerne er de samme som PodVoices i dag: en handling kræver, at rummets regel tillader den; lydstyrke over rummets loft sænkes til loftet (som PodVoice gør), og en start beder aldrig om mere end loftet; pause, afspil, næste/forrige, spol og lydstyrke afvises, mens en anden Spotify-konto spiller i rummet, men egen musik kan stadig startes. Shuffle, gentag og radio via Speakers er ikke omfattet, som i dag.
- En afvisning er en tydelig fejl i Home Assistant, der nævner rummet og handlingen (oversat, med egen fejlnøgle), aldrig en stille ingenting.
- Reglerne sættes af en administrator med den nye tjeneste `podconnect.set_speaker_rules` (fx ved at indsætte PodVoices `podview_control_policy`) og kan læses med `podconnect.get_speaker_rules`. De virker med det samme uden genindlæsning. Uden regler opfører PodConnect sig præcis som før.

## Control 0.10.49 — Spotify-pause respekteres, og PodConnect starter alligevel

- Når Spotify siger "vent" (HTTP 429, for mange forespørgsler), venter PodConnect nu hele den tid, Spotify beder om, før kontoen spørger igen. Før blev afspilningen hentet hvert 3. sekund under hele pausen, hvilket kun forlængede udelukkelsen (i dag ca. 1 t 50 min, 16/11 ca. 14 t). Uden ventetid fra Spotify ventes 30 s, derefter dobbelt så længe op til 15 min. I loggen står én linje, når pausen starter (med sluttidspunkt), og én, når den slutter.
- Under pausen sendes intet til Spotify: tryk, der kræver Spotify (fx søgning, bibliotek, kø og afspilningskommandoer gennem Spotify), svarer straks "rate limited … try again later" i stedet for at fejle langsomt. Sidst kendte afspilning vises fortsat, mærket som forældet (`stale_reason: rate_limited`).
- En 429 under opstart stopper ikke længere hele PodConnect. Før endte integrationen i "prøver igen" uden tjenester, så PodView, PodVoice og Home Assistant mistede al styring, til Spotify-pausen var forbi. Nu indlæses den, tjenesterne og rummenes afspillere virker med det samme (rummene kommer fra Speakers, ikke Spotify), og Spotify-tilstanden kommer af sig selv, når pausen er slut.

## Control 0.10.48 — Find musik kan vise kunstnere, album, podcasts og senest spillede

- Nye læsetjenester til PodViews nye Find musik: `top_artists` (dine mest spillede kunstnere), `saved_albums` (gemte album), `saved_shows` (gemte podcasts) og `recent_contexts` (de playlister, album, kunstnere og podcasts, du senest har spillet fra). Kun data fra din egen Spotify-konto; intet opdigtes, og ingen nye tilladelser kræves.
- Søgning beder nu højst om 10 resultater ad gangen. Spotify sænkede grænsen fra 50 til 10 i februar 2026, så søgninger med flere end 10 fejlede.
- Album, kunstnere og podcasts kan startes i et rum ad samme vej som playlister (testet).

## Speakers 0.26.103 og Control 0.10.47 — rummet siger, om det er din Spotify-konto

- Hvert rums afspiller i Home Assistant har nu `podconnect_account`: `own`, når Spotify-motorens indloggede bruger er den samme som PodConnects konto, `other`, når den med sikkerhed er en anden, og `unknown` ellers (fx intet spiller, eller rummet spiller radio). Intet navn opdigtes; Speakers sender kun en hash af brugeren, aldrig selve navnet.
- AirPlay fra en anden enhed kan endnu ikke ses: HomePod'erne giver ikke afspilningsstatus uden parring.

## Speakers 0.26.102 og Control 0.10.46 — startlydstyrke og pause/lydstyrke går altid igennem

- Musik starter på rummets egen lydstyrke og aldrig over 35 %, ad alle veje (kø, Find musik, stemme/Home Assistant, Spotify-appen og radio). Før startede kø og Find musik altid på præcis 35 %, også når rummet stod lavere.
- Pause og lydstyrke virker altid, også efter en start fra Find musik. Før kunne begge blive afvist ("pause failed", "Native route unavailable"), både fra PodView og fra Spotify-appen.

## Speakers 0.26.101 — lydstyrke kan sættes, mens der er stille

- Et stille rum tager nu imod lydstyrke. Den gemmes som rummets ønskede lydstyrke, og rummets første lyd spiller på den (dog aldrig over 35 %). Før svarede rummet "volume failed", og lydstyrken kunne ikke sænkes før start.

## Speakers 0.26.100 — pause melder ikke længere fejl

- Pause bekræftes nu ud fra Spotify-motorens egen pause, så OwnTones fejlsvar (HTTP 500), når HomePod'en allerede er stoppet, ikke længere giver "pause fejlede" og fejlbesked i PodView.

## Speakers 0.26.99 og Control 0.10.45 — pause og afspil virker, køen holder

- Pause og afspil i PodView virker og bekræftes, ligesom næste og spoling. "Højttaleren afviste handlingen …" kommer ikke længere ved almindelig pause/afspil (før: `pause failed` fra OwnTone, selvom musikken pausede).
- Afspil efter pause starter også HomePod'en igen.
- Køen flimrer ikke og bliver ikke tom under normal afspilning: flere skærme kan læse den samtidig, og en Spotify-opdatering midt i en læsning kasserer den ikke længere.
- Home Assistants advarsel om en forældet registreringsfunktion fra PodConnect er væk.

## Speakers 0.26.98 — ærlig rumstatus, enkel betjening, ingen låsning efter flyt

- `/api/rooms` siger kun "spiller", når rummets HomePod faktisk får lyd (Spotify-motoren spiller, OwnTone spiller, og HomePod'en er valgt). Hvert rum har nu `source` (spotify/radio) og `state` (playing/paused/connecting/idle), og det spillende rum har sporet (titel, kunstnere, album, cover, position, varighed). Før kunne Sofuss rum stå som spillende med en tavs HomePod.
- Nyt `POST /api/room-control`: pause, fortsæt, næste, forrige, spol og lydstyrke på et rum i ét kald. Sidste kommando vinder; radio og Spotify styres ens. Det gamle prepare/commit findes stadig for ældre PodView.
- Spotify-motoren låser ikke længere, når en flytning eller radio efterlader overdragelsen usikker: næste kommando går igennem (før: "alias registry unavailable" og afviste knapper indtil genstart). Overdragelsen til OwnTone forsøges som før.
- Supervisoren læser ikke længere motorens log for at genstarte den; låsningen, den reddede, findes ikke mere.

## Control 0.10.44 — én afspiller pr. rum

- Home Assistant har nu én `media_player` pr. PodConnect-rum (Køkkenalrum, Sofus, Freja). Tilstanden kommer fra Speakers (spiller/pause/buffering/ledig, Spotify eller radio, med cover og tidslinje), og knapperne er hver ét direkte kald – ens, uanset om musikken blev startet fra PodView, stemmen eller Spotify-appen. `play_media` vælger rummet og spiller dér.
- Telefoner, computere, biler og gamle Spotify-id'er bliver ikke længere HA-entiteter, og dem, ældre versioner har efterladt, slettes ved opstart. De kan stadig vælges som mål for flytning.
- Den gamle samlede Spotify-entitet er skjult (ikke slettet), indtil PodView er gået over til rum-afspillerne.
- Spiller egen konto på en anden enhed (fx iPhone), kan der nu også spoles derfra (`get_playback_controls`/`control_playback` tilbyder `seek`), så pause, næste, forrige og spol alle virker, uanset enhed.
- "Flyt til <rum>", mens egen konto spiller på telefonen, flytter nu musikken over på rummets højttaler (som at vælge rummet i Spotify-appen). Før valgte den kun rummet.

## Speakers 0.26.97 — hurtigere radiostart

- Radioens egen afspiller bruger nu samme korte startbuffer som Spotify (`buffer_ms`, standard 500 ms). Den manglede indstillingen og brugte OwnTones standard på 2250 ms, før lyden gik i gang — ca. 1,75 s af de målte 4,3 s.
- Hver radiostart logger én linje med millisekunder pr. trin (`radio: start timing outcome=playing outputs_read=… output_selected=… volume_set=… stream_queued=… playing=…`), så en enhedstest viser præcis, hvor tiden går. Ingen id'er eller indhold i linjen.

## Control 0.10.43 — udgivelse af 0.10.42-indholdet

- Samme Control som 0.10.42 (se nedenfor). 0.10.42's GitHub-udgivelse fejlede efter at tagget var oprettet, så HACS kunne ikke se den; 0.10.43 udgiver indholdet.
- Udgivelsesjobbet skriver nu den faste årsag, når det stopper (fx `Rejected: release creation failed`), i stedet for kun `Rejected`.

## Speakers 0.26.96 — Spotify Connect virker igen efter radio

- Radio-start på den HomePod, Spotify bruger, pauser Spotify og afslutter Spotify-sessionen rent (frisk, ledig Spotify-motor i baggrunden), ligesom når man vælger en anden AirPlay-kilde. Før tog radioens AirPlay-forbindelse HomePod'en fra Spotifys OwnTone; Native låste sig så (`alias registry unavailable or changed`, `custody_uncertain`), og hver overførsel fra telefonen, pause og spol fejlede indtil add-on-genstart. Spotify i et andet rum røres ikke.
- Sikkerhedsnet: logger Native at dens Spotify-custody er låst (`custody_unknown=true`, mislykket `retirement_prepare`), erstattes kun Spotify-motoren af en frisk proces, så snart intet spiller — uden 2 s ventetid, højst én gang pr. 20 s. Den gamle proces' nedlukningslinjer udløser ingen ny genstart. OwnTone og radio røres ikke.
- Radio-start venter ikke længere på Spotify-pausen oven i sin egen start (de kører samtidig), og radioen tjekker hvert 0,1 s om streamen spiller (før 0,25 s). Test: 0,6 s i stedet for ≥1,2 s for den del.
- En pause/fortsæt fra Spotify-appen efter et rumskift sendes nu altid straks videre til Control (før blev den tabt, indtil næste Spotify-poll).
- Radio-API'et (`/api/radio/*`) er uændret.

## Control 0.10.42 — hurtig betjening efter flyt, frisk kø, hurtig status

- Pause, næste og lydstyrke lige efter et rumskift er lige så hurtige som ellers: rum-betjeningens læsning afvises ikke længere, fordi Control selv lander Spotify-polls efter flytningen (før op til ~3,5 s med genforsøg). Konto, ejer, mål og Speakers-rute kontrolleres stadig ved afsendelse.
- Køen viser ikke længere afspillede numre efter skip: den gemte kø-læsning gælder kun for det nummer, den blev læst til; ved nummerskift læses Spotify igen (ellers op til 10 s gammel kø).
- Push fra Speakers (afspilningsændringer) genoptages inden for 2 s efter et rumskift i stedet for op til 60 s, så en pause fra Spotify-appen når HA hurtigt.
- Stemme/`media_player.play_media` (fx HassMediaSearchAndPlay) starter nu også musik, når Spotify-motoren er ledig eller kontoen spiller et andet sted (fx på iPhonen): Control vælger rummet som PodView (det spillende rum, ellers primærrummet Køkkenalrum) og starter via rummets Native-start, som overtager kontoen. Før: "Native content unavailable".

## Speakers 0.26.95 — enkel radio, Spotify altid først

- Radio er nu en almindelig DR-stream på sin egen afspiller. Sidste kommando vinder (som Spotify Connect/AirPlay): radio-start tager den valgte højttaler (Spotify pauses kun, hvis Spotify spiller netop dér), og enhver Spotify-kommando eller Spotify-afspilning på den højttaler stopper radioen først. Radioen holder kun en højttaler, mens den faktisk spiller; en mislykket start efterlader intet. Radio starter (også ved flyt) altid på den fælles startlydstyrke 35 %, samme regel som Spotify; kun en senere lydstyrke-handling ændrer den.
- Al radio-custody er fjernet fra Spotify-motoren (Native) og OwnTone: ingen radio-holds, parks, handoff, primary-readiness, reacquire eller primary-owner-lås. Pause, lydstyrke, prepare og flyt fungerer som i 0.26.64. Spotify-rettelserne efter 0.26.64 (kø, autoplay, diagnose, transfer) er bevaret.
- Ved hver opstart slettes alle gemte radio-holds/parks/custody-rækker i OwnTone-databasen og radio-filer fra tidligere versioner, inden motorerne starter (fx de gamle holds på Sofuss og Frejas HomePods, der gav 409-reacquire hvert 2. sekund).
- `/api/rooms` viser nu det rum, der faktisk spiller (OwnTone-rutens ejer): efter en flytning fra Køkkenalrum til Frejas står Frejas som spillende og Køkkenalrum ikke. Lydstyrken er højttalerens egen output-lydstyrke.
- Radio-API'et (`/api/radio/state`, `/api/radio/action`, `/api/radio/result`) har samme form. Nyt: `expected_*`-felter afviser ikke længere (sidste kommando vinder). `/api/radio/native-preempt` er fjernet (blev kun brugt internt).

## Speakers 0.26.94 — hver afvisning siger hvorfor (#140)

- Kø-læsning, kø-prepare/commit, lydstyrke, transport (pause m.m.) og højttalerskift logger nu én linje pr. afvisning eller uafklaret udfald med den første fejlende kontrol (fx `room_queue_prepare event=rejected stage=selection_not_in_read`, `room_move event=commit state=unknown cause=native_rpc_failed`). Kun faste navne; ingen konto-, rum-, sessions- eller tilbuds-id'er. Adfærd er uændret.

## Control 0.10.41 — kø, pause og lydstyrke efter Green 11. nov (#140)

- Hver afvist eller uafklaret kommando logger handling, udfald og årsag (`command event=not_accepted …`); kø-prepare logger den første fejlende kontrol (`room_queue_prepare event=rejected reason=…`), og Native-betjening fra HA-entiteten logger hvorfor ruten mangler (`native_command …`). Kun faste navne, ingen id'er.

- Valg af en kørække afvises ikke længere, blot fordi en almindelig Spotify-poll lander mens Speakers forbereder valget. Speakers kontrollerer stadig observation, session, kørevision, rute og writer ved prepare og commit; en ny ejer (epoch/konto) afviser stadig.
- Pause virker altid på Native-motoren: kan der ikke bindes en præcis rum-rute (fx efter et mislykket højttalerskift), pauser Control via Speakers' lokale `/api/stop` for primærrummet. Det kan aldrig starte eller flytte lyd; Fortsæt og øvrige handlinger er uændret lukkede uden rute.
- HA-entitetens lydstyrke viser den senest accepterede rum-lydstyrke, indtil Spotify melder en anden ændring (Spotify spejler ikke Speakers' rum-lydstyrke).

## Speakers 0.26.93 — frigiv gendannet radio-slot efter genstart

- Et gendannet, ukendt radio-park-slot fra en proces der er død frigives nu også når der ingen custody-række findes (Green-tilstanden efter 0.26.92). Kræver stadig: ingen session, ingen igangværende start, ingen åben Spotify-writer og ingen ventende cold-detachment. Hvert udfald (frigivet/bevaret + årsag) logges én gang.

## Speakers 0.26.92 — radio holder aldrig en højttaler efter radioen er væk

- OwnTone ejer radio-ejerskabet. Et forladt radio-hold frigives, når afsenderen er væk (anden proces end den nuværende, dvs. efter genstart), og der hverken er session, åben Spotify-writer eller igangværende start. Ingen Stop-kvittering opfindes; modtageren afgør selv sin gamle session.
- Native holder kun en cache: spørger OwnTone før en Spotify-start og dropper sit gamle parkerede radio-hold, når OwnTone ikke længere ejer det. En levende radio frigives aldrig.
- Ugyldige radio-handoff-rækker ved opstart blokerer kun deres eget output og logges (ingen tavs global blokering).
- Nye logs: `Radio orphan released/kept`, opstartsrækker og hvorfor `radio_target_blocked` afviser.

## Speakers 0.26.91 — diagnose speaker readiness

- Report the first readiness check that rejects a configured output for Spotify start or radio. Existing ownership, playback actions and recovery decisions are unchanged.

## Speakers 0.26.90 and Control 0.10.40 — Spotify autoplay queue

- Expose upcoming autoplay tracks through the existing room queue. Keep the remaining rows stable when autoplay becomes the active queue, and validate each explicit selection against the current session and audio route.

## Speakers 0.26.89 — recover fresh playback after a Spotify transfer

- Allow a new explicit Spotify choice after the previous speaker disconnects during a transfer, once Speakers verifies that the old writer and audio route are closed. Keep uncertain outcomes blocked and never replay the earlier request.

## Speakers 0.26.88 — recover playback after a cold radio restart

- Allow fresh Spotify and radio choices after Speakers proves the prior parked route is locally detached. Preserve the historical radio result and keep unresolved ownership fenced.

## Speakers 0.26.87 — recover fresh music choices after radio loses its output

- Allow a fresh radio or Spotify choice on the same speaker after the old radio sender is proven closed. Preserve the paused Spotify source until a new explicit action is accepted.
- Keep the earlier Stop outcome unknown and require an independently verified new owner for subsequent playback control and station changes.

## Speakers 0.26.86 — restore Spotify and radio availability after restart

- Read a confirmed local radio release on the next restart without restoring the old playback route.
- Recover availability after an interrupted Spotify start before the audio route opened, once the new process proves exclusive ownership and an idle audio pipe. Preserve the old result as unknown and require a fresh request to play.

## Speakers 0.26.85 — show the outcome of an audio-engine rescan

- Show accepted, blocked and unknown results from Rescan without retrying the operation. Keep the result visible while the speaker list refreshes.
- Preserve all existing audio ownership checks. An accepted rescan does not claim playback readiness.

## Speakers 0.26.84 — keep the primary audio owner across add-on updates

- Keep the primary Spotify FIFO in persistent add-on data. The Manager and both primary processes share one kernel lifetime lock so a successor can verify that its predecessor released ownership, including across PID namespaces.
- Recover an eligible legacy completed or retired Spotify record only after a confirmed host boot change and proof that the old FIFO is inaccessible and the new FIFO is idle. Open the idle gate without resuming playback.
- Keep the current receiver and subsequent controls available after an accepted queue selection that begins while Spotify is paused.
- If rolling back after new journal entries have been written, restore the pre-update Speakers data backup with the previous image.

## Control 0.10.39 — populate native queue titles without blocking controls

- Warm missing queue labels through the existing account reader in the background. Match labels by exact Spotify URI while preserving the native queue order, occurrence IDs and action authority.
- Bound refreshes and discard late results after account replacement or cancellation.

## Speakers 0.26.83 — identify blocked cold radio recovery

- Report the first failed cold START recovery check using finite diagnostic categories without private identifiers or request data.
- Recovery policy, playback actions and ownership checks are unchanged. This prepares the remaining Green radio investigation; it does not claim radio acceptance.

## Speakers 0.26.82 — keep queue changes and controls responsive

- Prevent passive radio ownership checks from blocking playback status and controls when a queue change fills the audio pipe.
- Preserve pending audio, the exact writer and session guards while inspecting ownership. Cancel passive reads when their request ends.
- Startup radio quarantine remains a separate investigation; this release does not bypass its ownership checks.

## Speakers 0.26.81 — identify unresponsive playback ownership

- Log whether a local Native status probe failed by timeout, transport, or HTTP response. An overdue local probe can report bounded forwarding, actor and worker function names without request data.
- This diagnostic release investigates controls becoming unavailable after an accepted queue choice. Playback and watchdog behavior are unchanged.

## Speakers 0.26.80 — recover radio after a retired Spotify room move

- After a restart, a recorded, fully retired Spotify room move can release the idle gate once the prior process is proven gone, the FIFO is quiet, and no receiver is active.
- Preserve the retirement receipt and leave unretired moves blocked. Startup does not resume playback.

## Speakers 0.26.79 — recover radio after a recorded Spotify retirement

- At cold startup, release the idle START gate for an already retired Spotify session when the prior Native process is proven gone, the FIFO is quiet, and no receiver is active.
- Preserve the retirement receipt. Unproven ownership stays blocked, and startup sends no playback command.
- Accept PodView radio actions that use compact task IDs while preserving their original receipts and replay protection.

## Speakers 0.26.78 — recover radio readiness after a completed Spotify START

- On startup, recover an old completed Spotify START when its process and FIFO checks prove that the previous writer and route are gone. This lets radio become available after a clean cold start.
- Unknown outcomes and unproven writer or receiver state stay blocked. Recovery preserves the old record and sends no playback command.

## Speakers 0.26.77 — keep Spotify-to-radio handoff when a descriptor disappears

- Prevent an unrelated disappearing Native file descriptor from closing the Spotify park at TEARDOWN. Every FIFO writer census now discards an incomplete scan and performs one fresh complete scan of the same live owner.
- A still-open writer and an unprovable scan are now logged separately. Real writer conflicts, repeated disappearance and changed process identity stay closed. No playback command is repeated.

## Speakers 0.26.76 — diagnose primary radio startup refusals

- Log the first failed check when OwnTone cannot prove an idle radio source. The reason distinguishes receiver availability, START or journal custody, and a present FIFO writer from an incomplete FIFO proof.
- Startup admission and playback behavior are unchanged.

## Speakers 0.26.75 — enable primary radio in the standard worker profile

- Enable radio controls when the standard Home Assistant worker profile confirms the same live Native owner on both startup reads. The previous primary startup gate rejected the worker profile even with valid owner proof.
- Keep radio idle until an explicit choice. Missing, stale or mismatched owner proof still blocks startup. Physical acceptance remains a separate result.

## Speakers 0.26.74 — preserve radio attachment during descriptor churn

- Prevent an unrelated disappearing Native file descriptor from rejecting a radio attachment after Spotify has parked. Discard the incomplete writer scan and perform one fresh complete scan of the same live owner.
- Keep real writer conflicts, permission errors, repeated disappearance and changed process identity closed. No playback command is repeated.
- Verified with the actual C motor and authenticated simulated receivers; installation and physical audio acceptance remain separate.

## Speakers 0.26.73 — radio through the existing speaker owner

- Play radio through the existing primary speaker route, preserving the Spotify session and queue. Change stations, stop and start radio again, or explicitly return to Spotify with Resume or a new selection.
- Keep the active speaker selectable when another configured speaker is unavailable. Require a fresh matching owner before enabling radio; recover exact no-effect refusals without resending a playback command.
- Cancel a staged Spotify selection without restoring its closed decoder; a fresh explicit selection gets its own start and the cancelled selection cannot commit later.
- Preserve unknown outcomes across restart and keep legacy sender authorization unchanged. Existing radio configuration and physical-acceptance requirements remain in place.
- The composed Manager, Native and OwnTone tests use authenticated simulated receivers. Publication does not imply installation or physical audio acceptance.

## Speakers 0.26.72 — report current native playback revisions

- Let Control wait for track changes, pause, resume and seek on the current native output through the existing Speakers state read. The hint carries only a revision.

## Control 0.10.38 — refresh local playback on native changes

- Advance the shared Spotify read when the current native output reports a change. PodView receives the confirmed Spotify observation, with ordinary polling available during disconnects and on external outputs.

## Speakers 0.26.70 — distinguish Native radio capability failures

- When Native checks the existing radio capability of configured speakers, log only changed aggregate counts for failed custody, unavailable or rejected HTTP probes, invalid identity, missing signing or pairing, and accepted capability replies. This locates the remaining startup blocker without changing readiness, playback, or authority.

## Speakers 0.26.69 — explain radio startup readiness

- Log only changed, sanitized native readiness results during radio startup. This diagnoses missing controller or receiver readiness without changing playback, permissions or retry timing; it does not itself fix unavailable radio.

## Speakers 0.26.68 — retain exact surviving queue occurrences

- Preserve the identities of the exact queue rows that survive a successful native queue selection, including identical song duplicates. Every later selection still requires a fresh observation and current owner, output and admission checks.

## Control 0.10.37 — opt-in native room seeking

- Clients can request seek capability through the existing playback and room-control reads with `include_seek`. The default response remains unchanged for older clients.
- Explicit seek uses the existing native room command, absolute position validation and exact owner/route checks; read requests never start playback.

## Control 0.10.36 — changes from other apps show up fast

- Fire a `podconnect_playback_changed` Home Assistant event once per real playback change (play/pause, track, device, volume, shuffle, repeat), after the new state is published. Dashboards such as PodView refresh on it instead of polling.
- Read Spotify every 3 s while music is playing (10 s otherwise), so changes made in the Spotify app appear within seconds.

## Control 0.10.35 — snappy room transport and volume

- Pause, resume, next, previous, seek, shuffle, repeat and volume on a native room are idempotent intents. They no longer wait for a newer Spotify Web API poll after a previous command, and a scheduled poll landing mid-command no longer rejects them. Owner epoch, account, target, capability and the exact Speakers route fence are still enforced at commit.
- Room controls stay offered right after a command, so the screen does not grey out Play/Next while Spotify catches up.
- A room-control read that races a scheduled poll is read once more instead of reporting the room as unavailable.
- Two short follow-up observations (≈1.2 s and 3 s) after each command let the shown state settle without waiting for the 10 s poll.

## Speakers 0.26.67 — distinguish journal denials during music start

- Record the first journal denial category in the existing OwnTone start log. Playback and journal admission stay the same.

## Control 0.10.34 — diagnose rejected queue reads

- Record the reason an existing queue read failed, with a short reference to the observed playback poll when available. The diagnostics preserve queue admission, command outcomes, and request counts.

## Control 0.10.33 — diagnose failed playback reads

- Record content-free failure and recovery outcomes for the existing playback/device reads, without extra requests, retries or changes to playback availability and command authority. This improves diagnosis; it does not claim to fix the intermittent music failure.

## Control 0.10.32 — pause the bound output across track updates

- Allow an explicit native room Pause to use a newer playback observation for the same owner and output, including track transitions. Preserve capability, target, command sequence, prepare expiry and Native route checks.

## Control 0.10.31 — show genuine Spotify playlist covers

- Preserve official Spotify playlist CDN covers in playlist search without widening album artwork or arbitrary URL admission.

## Control 0.10.30 — preserve controls across routine playback polls

- Keep passive room playback and volume observations valid when a routine Spotify poll only advances progress. Retain the captured observation deadline and strict action ownership checks.

## Speakers 0.26.66 — separate radio authentication

- Accept a dedicated transport credential on radio endpoints.

## Speakers 0.26.65 — isolated radio playback

- Add the isolated radio worker and guarded handoff between radio and Spotify output.

## Control 0.10.29 — identify available queue metadata

- Mark queue titles as known only when real metadata is available, preserving queue occurrence identities.

## Speakers 0.26.64 — repair selected-start test synchronization

- Synchronize the existing selected-start fixture when capturing the staged stream. Playback and admission behavior are unchanged.

## Speakers 0.26.63 — explain retirement preparation

- Log content-free Native retirement-preparation outcomes using fixed reason codes, preserving the existing ownership, retry and journal rules.
- Cover completed music shutdown and persistent-journal recovery with the existing composed Native and C fixture. The historical live failure cause remains unconfirmed.

## Speakers 0.26.62 — isolate output-start rejection

- Identify the first rejected output-start condition with content-free reason codes. Preserve admission, playback and retry behavior.

## Speakers 0.26.61 — identify rejected passive music start

- Log the first failed content-start read stage without account, media, tokens or raw payloads. No start, retry or admission behavior changes.

## Control 0.10.28 — retain runtime on OAuth renewal

- Keep the active runtime when OAuth credentials are renewed; a real configuration or reauthentication change still reloads the entry.

## Speakers 0.26.60 — precise rejection diagnostics

- Record the content-free command category and first rejected ownership field when playback control or transfer is refused.
- Preserve the existing admission guards, UNKNOWN handling and playback behavior; no automatic action retries.
- This release accompanies the PodVoice music-recovery repair. These diagnostics do not claim the remaining physical playback fault is resolved.

## Speakers 0.26.59 — immutable publication after fixture repair

- Publish the reviewed queue-metadata candidate with the deterministic recovery fixture. Runtime and Control 0.10.27 are unchanged from the 0.26.58 candidate.
- Use a new immutable image version because 0.26.58 was already published for one architecture before the test-only correction.

## Speakers 0.26.58 / Control 0.10.27 — queue metadata

- Resolve metadata for native queue occurrences in the background so titles, artists and artwork can appear on a later ordinary queue read without delaying playback controls.
- Keep native occurrence identities and order authoritative. Negotiate optional display metadata so older and newer Speakers and Control versions remain compatible.
- Provider failure or unavailable metadata leaves the existing fallback; publication, installation and physical playback remain separate verification steps.

## Control 0.10.26 — preserve playback response truth

- Treat only HTTP 204 as an empty playback response; reject malformed non-204 playback responses instead of publishing fresh idle. Speakers 0.26.56 is unchanged.

## Control 0.10.23 — preserve native queue freshness

- Keep the original native queue expiry while preparing track metadata, so processing time cannot invalidate an otherwise fresh queue in PodVoice. Preserve both wall-clock and monotonic source deadlines; command authorization and one-use execution are unchanged.
- Speakers 0.26.53 is unchanged.

## Speakers 0.26.53 / Control 0.10.22

- Restore the exact original attention lease after a completed START loses its
  AP2 session, using the existing control-only recovery constructor with unchanged
  ownership, receiver acknowledgement, drain and no-audio guards.
- Preserve original cleanup on released playing routes before ordinary route holds.
- Distinguish confirmed pre-admission recovery rejection from uncertain results;
  retain durable custody and require fresh exact-owner/CAS admission for a new attempt.
- Refresh playback and devices concurrently inside the original one-second command
  observation budget; retain independent observation timestamps and cancel/join.
- Use actual Native phase for exact-room transport offers while preserving generic
  Spotify disallows, freshness, owner and one-use command guards.
- Source and protocol regression evidence is separate from official CI, publication,
  installation, actual audible playback and visible Voice PE acceptance.

## Speakers 0.26.52

- Bind FIFO metadata watches to their input-thread source/setup generation so a
  delayed old stop cannot retire the successor watch.
- Anchor fresh selected START and playing MOVE timestamps at their first admitted
  PCM, fixing reproduced stale first-sync timestamps after held handshakes.
- Cap bound transport ACK time to the existing command slot and shared custody;
  preserve all lease durations, UNKNOWN refusals and ownership guards.
- Keep direct Native Pause/Resume on the exact purpose-bound completed START route,
  preserving its session, writer and controls through the real delayed STOP.
- Retain causal regressions in the existing Native/C gates and reuse their binaries
  for the composed CI cases. Manager and Control source0.10.21 are unchanged.
  Reviewed software/protocol evidence does not establish HomePod audibility;
  final official CI, publication, installation and physical acceptance are pending.

## Speakers 0.26.51

- Apply the retirement-only correction for an exact failed, C-completed START
  before its Native writer closes. A failed initial load receives no playback credit.
- Preserve UNKNOWN refusal, current-owner/writer-generation fences and the existing
  prepare → writer close/join → complete contract. C runtime, manager and Control21
  remain unchanged; no EOF allowance, retry or automatic playback is added.
- Reviewed causal regression covers the actual failure defer, C retirement, joined
  writer teardown and a later same-App writer. Official CI and physical acceptance
  remain open. Root owns the combined PodVoice82/Speakers51 delivery.

## Speakers 0.26.50

- Add finite diagnostics to the existing final START custody verifier; preserve
  UNKNOWN/refusal and every ownership guard. This does not claim an audio fix.
- Correct the separately proven pre-START transient buffering-position timestamp.
- Retain the actual Native+C paused/playing/EOF protocol reproducer in the existing
  C CI fixture. C runtime, manager, Control21 and PodView remain unchanged.
- Installed49 remains NOT accepted. Reviewed source is frozen for PR CI; merge waits
  for rebuilt50 Native+C protocol proof and final packaging review. Station continuation
  and physical acceptance remain open.

## Speakers 0.26.49

- Correct only the Native bootstrap physical-predecessor request when no prior
  physical writer/custody exists; preserve semantic current-owner/alias fences.
- Add the existing C HTTP fixture regression for self-predecessor409 versus eligible
  absent-predecessor200, retaining active/UNKNOWN/stale-owner refusals. C runtime,
  manager, Control21 and PodView remain unchanged.
- Independent Native/C source review and exact cumulative replay pass. Station continuation and physical acceptance
  remain open; no publication/installation or audible success claimed.

## Speakers 0.26.48

- Correct the existing publisher/CI negative-token fixture so its invalid token is
  guaranteed distinct from the minted valid token. The47 AMD64 publisher failure is
  retained as failed; this successor requires its own official CI/publication.
- Runtime bytes are identical to47: C, Native34, manager and Control21 are unchanged.
  Root skips47 installation and delivers one combined48 after its required gates. Station continuation
  and physical acceptance remain open; this fixture correction claims neither.

## Speakers 0.26.47 (candidate)

- Reviewed bounded Native exact supplied-track handling for unavailable later context
  pages, preserving strict identity and existing START/owner fences.
- Station continuation remains incomplete; this does not claim all radio playback fixed.
- Speakers46 manager/C runtime, Control21 and the existing33 Native patches stay unchanged.
- No publication, installation or physical acceptance is claimed for this candidate.

## Speakers 0.26.46 — current-owner restart and first transfer (candidate)

- Admit ordinary Connect routing only from the current fresh transfer credit; preserve no-write state before a transfer and the existing owner/namespace guards.
- Compose the reviewed Native initial prepared-stream bootstrap and App.Close writer/decoder JOIN with ordered manager Native-before-C shutdown and pair replacement; one unpublished cumulative overlay retains the first32 stable patches.
- Bound manager teardown inside55s, s6 manager kill at60s and outer Home Assistant stop at70s; successful cleanup returns immediately, with no added playback or speech wait.
- Preserve unknown journal quarantine, current-owner admission and Control0.10.21. C20 production stays unchanged; source/fixture checks, official CI, install and physical acceptance remain separate.

## Speakers 0.26.45 — acknowledge current pause without transport feedback

- Acknowledge an exact consumed ordinary bound Pause without granting protected START resource retention; preserve current route, custody, expiry and unknown-owner guards.
- Retain only the proved completed MOVE owner during a bound Pause; reject a changed writer, reader, route, custody or successor.
- Carry the same paused START/MOVE owner through an exact successful volume operation, including a held delayed-stop race; failed, drained or unknown operations gain no owner or replay authority.
- Preserve an exact bound Resume owner across an already armed STOP until actual PCM restarts playback and cancels that timer; foreign or changed owners cannot inherit retention.
- Keep the current Native bound transport as the logical play/pause owner. Suppress the legacy C/Spotify feedback loop when that capability is present, and log acknowledgement only after successful legacy HTTP completion.
- Correct the existing Native START fixture to join its original asynchronous missing-writer cancellation before asserting replay adds no requests. Native production patch hunks and Control0.10.21 stay unchanged.
- Cover the ordinary same-writer pause, real delayed STOP and PCM/AP2 resume in the existing C receiver fixture. Physical sound/volume/timeline acceptance remains pending; software proof alone is not an audible result.

## Speakers 0.26.44 — retire closed routes before the next Connect

- Complete exact protected START retirement in the same C process: revoke only its old selected route and custody, retain the durable journal and replay guards, and admit the next normal FIFO source without starting or autoselecting an output before the current room is primed and selected.
- Preserve the live paused Native context during idle. Remove the unbound automatic physical release; manual Release now returns an explicit unsupported response before any playback or output effect. Removing an alias still tears down only its captured runtime.
- Keep the Native32 engine unchanged. Source regressions and review do not establish delivery or audible acceptance of every music flow.

## Control 0.10.21 — current output observation

- Add optional include_output to get_playback_snapshot. The closed playback.v2 response joins account metadata to the current Native alias and C output facts; the default playback.v1 response remains unchanged.
- Preserve account owner, poll, body and original freshness checks across passive reads and failure paths. Ambiguous, changed or unavailable output has no binding; passive output facts grant no playback controls or physical-release claim.

## Control 0.10.20 — account playlist catalogue

- Add the response-only get_user_playlists service for the selected configured Spotify account: at most20 owned or followed playlists from the first page, with explicit coverage and whether more pages exist. Return actual playlist names, URIs and optional Spotify covers; create no DailyMix/daylist or playback authority.
- Preserve exact account/runtime/owner-epoch guards across OAuth and provider reads, an eight-second/256KiB bound, and no rate-limit retry or redirect following. Existing account permissions and sign-in are unchanged.
- This Control release pairs with the reviewed PodVoice77/UI catalogue consumer. Speakers remains0.26.43 with byte-identical Native/C source; publication, installation and real catalogue/UI acceptance are separate gates.

## Speakers 0.26.43 — explicit paused Connect Resume candidate

- Correlate the initial paused observation with its accepted transfer. A fresh authenticated explicit Resume can supply one bounded route credit for the current owner; ordinary Pause, source changes and stale events cancel or refuse it.
- Preserve no-effect temporary busy while the exact fresh retired FIFO reader awaits actual PCM. The production watcher must admit that reader before volume35 and current-room selection can construct the route. No pre-PCM selection or automatic Play is introduced.
- Keep Control 0.10.19, existing deadlines, unknown-owner quarantine and the reviewed42 terminal continuation. Software regressions and source composition do not establish publication, installation or audible HomePod acceptance.

## Speakers 0.26.42 — terminal START continuation candidate

- Carry the existing retired-known FIFO reader permission through ordinary by-ID Connect autostart after C restart and the exact fresh-input/route-prime join. Retained in-memory START slots remain refused.
- Preserve the durable journal, current owner and route checks, nonterminal/unknown quarantine, and unrelated custody or attention refusals. Control remains 0.10.19.
- This candidate is held for final C regression results, independent review and the actual Green journal branch. Publication, installation and audible playback are not established.

## 0.26.41

- Failed track loads now retire their exact playback owner and stop the false advancing playback state. Restricted or unsupported tracks still use the existing bounded skip to the next playable track.
- Keep Pause and Stop responsive when the Spotify audio FIFO is full and its reader is not consuming. Interrupt and join the current writer without reclaiming another route or automatically replaying playback.
- Preserve the unwritten audio on ordinary resume, and discard old buffered audio at an explicit source change or seek while retaining the prior paused state.

## Speakers 0.26.40 — OwnTone C build compatibility

- Replace three static START atomic initializer spellings with equivalent C constant initializers. The official pinned OwnTone build for 0.26.39 failed while compiling `src/outputs.o` because its headers did not define `ATOMIC_VAR_INIT`; the Native job passed, and the C owner modes did not run.
- Preserve the guarded transfer and transport behavior in 0.26.39 and Control 0.10.19. The 0.26.39 images were already published under their immutable version; this correction uses a new 0.26.40 candidate. Official C execution, Green installation and audible playback remain unverified for this correction.

## Speakers 0.26.39 — guarded transfer recovery and transport continuity

- Preserve paused playback through guarded Next/Previous transport handling.
- Reject Play, Pause and Seek when no output exists after a failed stream open; do not acknowledge transport changes that never happened.
- Retire only a proven closed prior output owner before an explicit fresh transfer; current-owner output failures retire through the existing owner lifecycle, while stale failures remain inert. These software changes do not establish the cause of the reported field audio failures or prove audible playback.

## Speakers 0.26.38 — preserve START route ownership during gated starvation

- Keep draining the exact FIFO and processing EOF while the START output gate is closed. Intentional writer quiescence must not invoke legacy starvation suspend/flush/resume and replace the pending route callback.
- Preserve normal open-gate starvation recovery, genuine host-timer overrun safety, existing eight-second C deadline, Native ownership and UNKNOWN/no-replay behavior. Control remains 0.10.19.
- Extend the existing actual AP/FIFO successor regression through gated starvation, exact35 route/open/completion and the ordinary starvation control. Source review and exact-body reproduction establish the callback-owner defect; mandatory Linux execution, release, installation and corrected field acceptance remain separate pending gates.

## Speakers 0.26.37 — content-free START failure diagnostic

- Record only the finite failed START stage, last validated C phase, conservative error class and terminal outcome in the existing Native owner log. No content, identifiers or raw errors are logged.
- Preserve source ownership, original cancellation/finish order, deadlines and UNKNOWN/no-replay behavior. Distinguish a Native consume failure from its subsequent cancellation cleanup; Control remains 0.10.19.
- Supersedes the unmerged/unreleased 0.26.36 candidate after correcting its new consume-failure fixture's shared outcome assertion; production diagnostic behavior is unchanged.
- This diagnostic does not fix the second fresh START failure observed on Green 0.26.35. Source review and static checks pass; official Linux execution, publication, installation and field acceptance remain separate pending gates.

## Speakers 0.26.35 — same-FIFO reader handoff

- Keep a temporary read-only reference to the same FIFO during its synchronous reader replacement. This closes a demonstrated gap where the old input and watcher readers could both close while the existing Native writer was still active, causing EPIPE.
- Preserve FIFO path/inode identity, source ownership, epochs, cancellation and deadlines. The keeper reads no bytes and grants no output authority; UNKNOWN playback requests are not replayed. Control remains 0.10.19.
- Green 0.26.34 reported EPIPE followed by insufficient data, but its exact failing phase is unknown. Local causal probes reproduce the source hazard; official Linux regression execution, image publication, Green installation and live playback proof remain pending.

## Speakers 0.26.34 — Vorbis source retirement cleanup

- Correct the native Vorbis decoder cleanup order when retiring a displaced audio source: clear Block, then DSP, then Info. The Speakers 0.26.33 log recorded a SIGSEGV in `vorbis_dsp_clear` during that retirement path.
- Preserve the existing source/START ownership, cancellation, repeated-close and partial-initialization guards. Control remains 0.10.19.
- Add real libvorbis cleanup regressions to the existing native Linux test/vet gate. Official Linux execution, immutable image publication, Green installation and physical playback acceptance remain pending; this source change alone does not prove them.

## Control 0.10.19 — 2026-10-19
- Extend the existing operator identifier diagnostic with a bounded fresh Spotify profile read and separate stored/fresh/native byte-comparison enums. No profile or identifier is returned, no identity is rewritten, and playback authority remains unchanged.
- Speakers remains 0.26.33; this integration update diagnoses stale stored profile IDs without treating AP/Web API identifiers as equivalent.

## Speakers 0.26.33 — accepted Connect transfer recovery candidate

- Keep the same accepted Connect transfer pending within its existing five-second lifetime only after the native output owner explicitly proves a temporary refusal before any volume effect. Recheck the exact run, source, ordinal, alias and output ownership before routing.
- Unknown requests, ordinary failures and failures after selection remain terminal. Persisted START ownership, quarantine and attention guards remain enforced; no automatic replay or new timeout.
- Baseline Speakers0.26.32 and Control0.10.18 are published and installed on Green. This successor is a candidate: focused software checks and independent review are separate from official Linux CI, publication, installation and actual playback acceptance. Control remains0.10.18.

## Speakers 0.26.32 / Control 0.10.18 — candidate, unpublished

- Speakers retains a still-owned paused HomePod session only after the actual guarded Native Pause succeeds and confirms its one-use C token. The existing stop timer re-proves current C START/source/reader/writer/route/session ownership; stale confirmation, competing C ownership, source loss and resumed playback retire retention. No automatic Resume, stale route identity or new timeout.
- Control projects the first canonical Spotify playlist image as `playlist_cover` only when the optional advertised `include_artwork` argument is true. Legacy calls still receive exact URI/name rows; newer consumers negotiate the optional field through existing HA service discovery. Missing or invalid images leave playlists usable without artwork. No image fetch, private provider metadata or command-authority change.
- Source/package review and controlled local checks are recorded separately from the mandatory official Linux Native/C and HA framework checks, immutable image prebuild, exact-source promotion, publication, installation and physical acceptance. None of those delivery gates is implied by this candidate entry.

## Speakers 0.26.31 — native receiver owner contract

- Accept the existing Native and OwnTone connection/session identifier limit of255 bytes during exact-room transport reads; the manager previously rejected valid161–255-byte identifiers with `receiver_proof_unavailable`.
- Preserve exact account, engine, room, HomePod, alias incarnation/registry, current receiver and output ownership checks. Oversized identifiers still reject. No routing, released-marker, replay, volume or Control contract changes.
- Add causal manager read regressions and wrong-owner negative cases. The source-contract mismatch is reproduced; whether it caused the observed Green player failure remains unconfirmed. Publication, installation and physical acceptance are separate checks.

## Speakers 0.26.27 / Control 0.10.17 — combined candidate, unpublished

- Carry the reviewed terminal manual Next continuation from the unpublished Speakers 0.26.26 draft without changing its native source bytes.
- On a failed room-transport read, Speakers returns one of four fixed diagnostic reasons with the existing HTTP 409, `room_transport_unavailable`, and no-retry contract. Control forwards only those reasons; malformed or legacy failures stay closed. Playback authority, owner proof, and command admission are unchanged.
- This is an isolated source candidate. Official Linux native and Home Assistant framework checks, publication, installation, and physical acceptance remain open.

## Speakers 0.26.25 — released-route ownership candidate

- Join the current receiver and OwnTone START owners before a released, playing route enters alias recovery. A current START or unknown owner holds the released marker and skips volume and output-selection writes; only explicit clean absence enters the existing guarded recovery.
- Let a loaded, released paused session offer only Resume through the exact current room-transport owner. Recheck source state and both owner identities after preparation and before final commit. Preserve ordinary nonreleased MOVE transport and the existing Control 0.10.16 public response.
- Add bounded current START proof to OwnTone's private bound-state reply and causal Native/manager regressions. Source review and focused inert tests passed; compiled native CI, immutable image publication, installation and physical playback acceptance remain open.

## Speakers 0.26.24 — deterministic startup fixture release

- Wait for the real OwnTone library worker's initialization before the queue fixture acquires its held database writer. The observer alarm and actual held-lock/player-admission assertions remain; production behavior is unchanged.

## Speakers 0.26.23 / Control 0.10.16 — queue occurrence candidate

- Add a distinct room queue purpose on the existing Native and OwnTone output owners. A read joins the current Native writer and C reader without staging a track; a selected opaque occurrence is staged on a detached list, pinned to the same route, then committed once through the guarded Native player. Duplicate songs retain separate occurrence IDs and manual queue order.
- Add `get_room_queue_controls`, `prepare_room_queue`, and `control_room_queue` to the existing exact-account Control owner. Prepare is effect-free so the caller can recheck its current grant before commit. A stale owner, route, writer, occurrence or deadline rejects; an uncertain commit is consumed without retry. Existing queue and transport services retain their prior contracts.
- This draft has source and patch replay reviews. Linux Native/OwnTone execution, Home Assistant framework tests, immutable images, publication, installation and audible acceptance remain separate gates.

## Speakers 0.26.22 / Control 0.10.15 — combined candidate, unpublished

- Candidate bundle for the reviewed native room-content and room-move contracts, with independent Speakers and Control versions. Existing account, room, source, grant, queue, volume and one-use ownership checks remain part of the contract.
- This entry records candidate scope only; it does not claim all behavior complete or physically accepted. Source checks, independent review, immutable image publication, the exact Control GitHub Release, installation and physical acceptance remain separate gates.

## Speakers 0.26.21 / Control 0.10.14 — combined candidate, unpublished

- Add an explicit read-only account-identifier diagnostic for the current native engine. Ordinary identity reads remain unchanged; optional account observation is bounded to the actual engine and current connection, and reveals no raw username or credential.
- Control compares only with the existing configured account identifier. Identifier equality/difference is diagnostic and does not admit playback or bypass Spotify device/account/currentness guards.
- Add current native queue observations and one-use occurrence selection through the serialized player, bounded manager and existing exact-account Control command owner. Preserve duplicate songs and manual queue order; changed/cancelled/consumed source rejects without URI/index/Next fallback or automatic replay.
- Preserve native autoplay and fixed start-volume ownership. Source reviews/tests, immutable images, publication, installation and physical acceptance remain separate.

## Speakers 0.26.20 — released paused URI-start candidate, unpublished

- Recognize an exact current-alias logged-in paused engine with a released output as a fresh native start claim. Ordinary selected pause/resume retains manual volume; unselected state alone grants no readiness.
- Prime the shared configured start volume before selecting the exact output; preserve source/alias/readback and one-use lease guards. Keep the release marker until actual observed-playing reclaim.
- Source candidate only. Independent review, native checks, immutable image publication, installation and physical volume acceptance remain separate. Control 0.10.13 playlist work below is retained.

## Control 0.10.13 — playlist context candidate, unpublished

- Add bounded `search_playlists` through the existing exact-account Spotify API owner, returning actual playlist URI/name and current owner epoch. Search adds no playback authority.
- Add `get_context_play_controls` and the explicit `play_context` command to the existing native command owner. Context starts reuse the same exact device/room/output/start-policy proof, native prepare/commit and one-use command receipt, then send Spotify's existing `context_uri` form.
- Preserve native autoplay and the single Speakers-owned start-volume policy. Changed/stale native proof and uncertain commit fail closed; duplicate requests do not repeat playback. Caller-owned exact source selection and grants remain required.
- Speakers remains0.26.19 with no engine/add-on/configuration changes. This is source preparation only; no new model budget, grant, release, installation or audible acceptance is implied.

## Control 0.10.12 / Speakers 0.26.19 — native start policy

- Use one Speakers-owned fixed start level for fresh native starts, transfers and reclaimed output; retain manual volume changes during a held session.
- Bind Control native starts to the exact engine, room, output, policy revision and alias incarnation. Native preparation issues a short-lived one-use lease; stale ownership and unknown outcomes fail closed without replay.
- Keep native autoplay and normal transport ownership. No PodView-specific volume policy. PodVoice consumers must supply the native contract before selected-track starts can be admitted.
- Release gate: build immutable Speakers images before advertising the add-on version on main; release Control under the exact manifest tag after required checks. No installation or audible acceptance is implied.

## Control 0.10.11 - bounded selected-track playback

- Offer `get_track_play_controls` for one exact configured account and Spotify device, including an inactive device only when the current provider observation identifies it, it is unrestricted, and its volume is known.
- Add `play_track` to the existing direct-device command owner. It requires an exact Spotify track URI and an explicit approved maximum volume; owner, poll, device and current volume are rechecked before one provider send. Uncertain outcomes are not retried.
- The caller must independently authorize the selected song and controller scope. This release adds no configured-speaker alias command or physical playback confirmation. Speakers is unchanged; installation and audible acceptance remain separate.

## Control 0.10.10 - bounded PodView Spotify reads

- Add optional validated Spotify artwork to playback, queue and library track reads, while keeping account ownership exact and preserving one-account compatibility for library reads.
- Add the read-only `search_tracks` service for bounded Spotify track-catalogue results, bound to an exact configured account and with validated optional artwork.
- Search adds no playback command. Installation and physical playback verification remain separate from the released integration.

## Control 0.10.9 - scoped direct playback commands

- Add exact-account, exact Spotify device playback controls through the existing provider owner, with current capabilities, fresh observation and guarded OAuth/send admission.
- Preserve bounded command receipts and monotonic replay protection across response eviction. Uncertain sends are not retried; provider acceptance remains separate from observed or audible playback.
- No configured-speaker alias controls, automatic transfer, new credentials or Speakers update. PodVoice pairing and administrator scope remain separate requirements.

## Control 0.10.8 - observed playback and account queue

- Expose read-only, exact-account playback and queue services for PodVoice/PodView. Playback comes from a successful provider poll with explicit freshness, not optimistic entity state.
- Preserve ordered queue duplicates with snapshot-scoped IDs, bounded reads/cache/rate limits and account replacement fencing. No playback commands or new credentials. Installation and audible playback verification remain separate.

## Speakers 0.26.18 - keep RSS metadata outside the native writer

- Prepare RSS stream metadata before the atomic playlist/database update, so a slow metadata read does not hold the database writer needed by the native player.
- Preserve playlist ordering, rescan behavior and rollback on failed updates. This addresses the remaining RSS writer boundary; it does not establish the cause of a previous home Connect failure or a general startup deadline. Physical playback acceptance remains pending.

## Speakers 0.26.17 - preserve current Connect transport

- Reject obsolete Play/Pause decisions when Spotify playback state, the selected speaker or the engine source changes during pending native reads.
- Preserve rapid playback controls and already admitted commands; late completions cannot overwrite newer transport decisions. Physical Connect playback acceptance remains pending.

## Control 0.10.7 - named speaker room settings

- Show each configured speaker name and the room selector through complete Danish and English Home Assistant translations.
- Keep account options, URL validation, exact speaker identity checks and the final atomic settings save unchanged. Speakers playback is unchanged; installed room and audible transfer acceptance remain separate.

## Control 0.10.6 - available speaker targets during slow reads

- Read Spotify devices, configured speakers and observed outputs independently within one catalogue response budget. Keep every completed fresh target and report unavailable target types explicitly.
- Cancel and join unfinished reads before returning; preserve account validation, room metadata, discovery profiles and playback authority. Actual home target-read and transfer acceptance remains pending.

## Speakers 0.26.16 - native player startup admission

- Initialize durable native custody through OwnTone's existing shared-cache database owner and admit the player only after its thread initialization succeeds.
- Refuse failed startup before serving player requests, joining the failed thread without queueing commands to an absent event loop. Physical startup, playback and recovery acceptance remains pending.

## Speakers 0.26.15 — confirmed attention retirement

- Report an expired voice attention lease as retired only after every original speaker cleanup is durably confirmed. PodVoice can then close the affected conversation without repeatedly renewing that lease.
- Keep pending or failed restoration retryable; preserve newer speaker ownership and the original release identity. Physical recovery and next-wake acceptance remains pending.

## Speakers 0.26.14 — preserve playback when transfer preparation fails

- Resolve the incoming track in a lazy Spotify context before committing the selected speaker and transfer state. A rejected page lookup preserves the current playback and speaker.
- Preserve the existing behavior after successful preparation; later media-load failures remain a separate boundary. Physical Spotify Connect attachment acceptance is pending.

## Control 0.10.5 - rooms for configured speakers

- Choose a Home Assistant room for each configured speaker in account settings; clear the selection to remove the association.
- Offer room names and aliases only while the exact configured speaker and selected HA room still exist, through a separate read-only discovery profile.
- Preserve both existing discovery profiles for independent Control and PodVoice updates. Playback authority is unchanged; room-transfer acceptance remains pending.

## Control 0.10.4 - contextual music target discovery

- Offer verified Home Assistant entity names, aliases and areas for current Spotify targets through a separate read-only contextual service.
- Preserve the original target discovery reply and descriptor for older consumers; Control and PodVoice can update in either order.
- Disabled, ambiguous or offline registry entries do not create playback targets. Playback and Speakers behavior are unchanged.

## 0.26.13

- Build native recovery tests against the current SQLite extension before installation; preserve runtime behavior and all owner checks.
- Print the native test failure log when image checks fail, while keeping installation after successful checks.

# Changelog

All notable changes to PodConnect. Two components version independently:
**Speakers** (HA add-on, `podconnect/config.yaml`) and **Control** (HACS integration,
`custom_components/podconnect/manifest.json`).

Format loosely follows [Keep a Changelog](https://keepachangelog.com/).

---

## Speakers 0.26.12 — candidate 2026-10-09
- Retain each conversation's original speaker cleanup across manager and audio
  engine restarts; block a new wake until every original speaker is restored (PV #111).
- Persist the latest speaker volume and restore it through the exact native
  cleanup owner, including speaker handoffs and interrupted acknowledgements.
- Physical crash, reconnect and next-wake acceptance remains pending.

## Speakers 0.26.11 — candidate 2026-10-09
- Keep the previous speaker selection and command when Spotify refuses a play or
  transfer context before preparation completes (PC #10/#13).
- Backport provider-supplied context URLs and preserve their query parameters for
  initial resolution and lazy pages, using the existing Spotify connection.
- Physical Connect transfer and continued playback acceptance remains pending.

## Speakers 0.26.10 — candidate 2026-10-09
- Reject a stale room selection before its native duck command when the room map
  or Connect selection changes during an output-state read (PC #8/#9).
- Retain an already admitted duck's original lease for one compensating restore;
  preserve the existing room-selection and cleanup owners.

## Speakers 0.26.9 — candidate 2026-10-09
- Backport OwnTone’s HomePod OS 27 compatibility fix: use the dedicated AirPlay
  User-Agent, while preserving the general User-Agent and allowing an AirPlay
  override. Physical receiver acceptance remains a separate check.

## Speakers 0.26.8 — candidate 2026-10-09
- Validate transfer tracks and contexts before changing playback state; retain the
  preceding transfer timestamp when context preparation fails.
- Handle station tracks without metadata safely and preserve valid queues, lazy
  pages and normal autoplay behavior.
- Report failed native output activation to the existing routing owner rather than
  acknowledging the selection as successful. Physical HomePod activation remains
  a separate acceptance check.

## Speakers 0.26.7 / Control 0.10.3 — candidate 2026-10-09
- Retry missing current-connection registration at the next existing state or
  volume update; only accepted NEW_DEVICE registration credits readiness.
- Treat historical playback-ready events as observations, preserving current
  session status and pending status replies. Spotify visibility remains unproven.
- Keep configured room IDs and selected aliases aligned across local Connect
  updates; expose compatible Home Assistant target discovery and playback controls.
- Fence native attention commands and callback lifetimes by exact ownership,
  reject expired admission after delayed state reads, and retain the original
  grant for cleanup. Restore only through the existing native completion path.
- Describe a selected output, Spotify activity and a requested tone accurately;
  a request does not prove audible playback. The tone response uses `requested`
  instead of the unverified `playing` field.
- Final checks, publication, installation and physical acceptance are pending.
  Spotify discovery latency, provider acceptance and room behavior remain open.

## Speakers 0.26.6 — candidate 2026-10-08
- Resolve a dealer-play context before changing active state, play origin, suppressions,
  or shuffle/repeat overrides. A rejected context keeps the preceding playback state.
- Preserve the existing context-loading path after successful resolution and leave
  alias intent, API playback, autoplay and retry policy unchanged.
- Add real-handler regressions for rejected contexts and subsequent preparation;
  apply the same fourth engine patch in Docker and the existing CI checks.
- Engine checks, publication, installation and physical acceptance are pending.
  This change does not explain the provider's playlist rejection or prove native playback.

## Speakers 0.26.5 — 2026-10-08
- Preserve the latest Connect room selection across delayed output catalog and status
  responses, reconnects, and repeated selections. Stale replies cannot overwrite a
  newer accepted room, transport, or volume observation.
- Reclaim the current alias after idle release without first selecting the primary
  room. Keep existing retry and polling intervals.
- Describe reclaim as a request and target level; desired output acceptance alone
  does not prove native playback or applied volume.
- Manager tests, race checks, vet, both Linux builds and eight composed bridge
  regressions passed. Spotify visibility, physical transfer and duck ownership
  remain separate open issues.

## Speakers 0.26.4 — candidate 2026-10-07
- Seed Spotify Autoplay from the track that actually finished when a single-track
  request has no context URI. Preserve existing playlist/album contexts and recent
  tracks; clone only the outgoing resolver request.
- Pin and test the exact patched Spotify engine, including autoplay-off, existing
  queues and repeat paths. Do not retry playback or change room selection.
- Single-track requests can have an empty context URI. Provider acceptance and
  audible continuation still require installation and physical verification;
  this candidate does not close the reported next-track issue.

## Speakers 0.26.3 — 2026-09-27
- Exhausted Spotify AP/Dealer sessions now return failed health and reject commands,
  allowing the existing supervisor to restart the engine instead of retaining a
  responsive but stranded session. Brief upstream reconnects and unpaired idle are preserved.
- Recheck Avahi registration every five seconds and restore the current name, port
  and TXT after advertiser loss. Bound DBus calls and reconnect authentication; fence
  shutdown so late checks cannot re-advertise a stopped process.
- Recovery never repeats playback commands. This fixes proven source failure paths;
  same-release reboot/network and Spotify visibility checks remain required before
  claiming the reported disappearance is resolved.

## Control 0.10.2 — 2026-09-27
- Replace optimistic playback, shuffle and repeat state with the first successful
  poll started after command acceptance, including contradictory state and device transfer.
  Failed or older polls cannot confirm the command; no playback actions are retried.
- Preserve Spotify search order within each result type instead of re-ranking by
  title alone and popularity, which could promote the wrong artist or a literal title.
- Report search and personal-library API failures as errors rather than empty results.
- Speakers remains 0.26.2; this release does not claim physical discovery or wake improvements.

## Speakers 0.26.2 / Control 0.10.1 — candidate 2026-09-27
- Keep the existing output-connection retry pending when OwnTone rejects selection,
  including reclaim after idle release. A failed selection no longer reports success.
- Return failed play/stop outcomes and missing Spotify sessions truthfully. Panel Stop
  displays failures; Control reports search, library and playback errors to Home Assistant.
- Never replay a playback action automatically after an uncertain result.
- Regression coverage: rejected selection followed by recovery, disconnected backend,
  command status codes and panel feedback. Physical reboot/discovery proof remains pending;
  this candidate does not claim to solve every Spotify-engine disappearance.

## Speakers 0.26.1 — 2026-09-05
- Preserve the selected Connect room when a Spotify Web API command addresses the
  engine with alias 0. Explicit room selections still switch rooms. Invalid saved
  aliases fall back to the primary room.
- Run resolver and real dealer-handler regressions while building the pinned engine.
- Physical mobile auto-attachment still requires verification after installation.

## Speakers 0.26.0 — 2026-06-29  (Add-speaker picker: auto-refresh + Rescan)
- **The "Add speaker" picker auto-refreshes** every ~3 s while open. Discovery is passive (the manager
  reads OwnTone's current mDNS-built AirPlay output list — it doesn't actively scan), so a device that
  powers on / re-announces mid-flow now appears on its own without closing and reopening. The current
  selection is preserved across refreshes; the list also reads "free **AirPlay** device(s)" since it
  legitimately includes any AirPlay receiver (HomePods, Apple TVs, AirPlay TVs, Macs), not only HomePods.
- **New ⟳ Rescan button** (`POST /api/rescan` → `roomRuntime.restartOT()`): forces a fresh mDNS browse by
  gracefully restarting the primary OwnTone, for a device OwnTone missed entirely (e.g. powered on long
  before you opened the picker). Confirms first — it briefly interrupts playback.
- Manager `go vet`/`go test` green (+ darwin cross-build).

## Speakers 0.25.2 — 2026-06-28  (Cleanup: dead code removed + ws reconnect-log noise fixed)
- **Removed dead code:** `selectHomePod` (select.go) and `healBinding` (rooms.go) — the old per-room
  HomePod pin / self-heal-on-rename, unused since alias mode became the only mode (0.25.0). `matchOutput`
  stays (used by the alias router + reclaim). Tidied the stale comments that referenced them.
- **Fixed the recurring `/events` ws reconnect noise** (`websocket connection errored:
  StatusNoStatusRcvd` every ~31 s): the 20 s keepalive PONG didn't reset the 30 s read deadline, so an
  idle event stream timed out and reconnected. The ws reader now extends the read deadline on PONG/PING
  (liveness). A truly dead peer still stops ponging → deadline fires → reconnect + poll fallback.
- Manager `go vet`/`go test` green (+ darwin cross-build). No fork/patch change.
- **Research note (the one viable path for simultaneous multi-account/multi-room):** a deep research
  pass concluded that "different people, different accounts, different rooms, at once" is structurally
  *reachable* (different accounts ⇒ independent Spotify streams ⇒ no #793, and AirPlay PTP-319 is a
  receiver- not sender-rule). The ONLY viable architecture is a **hybrid**: keep single-engine
  device-aliases for the primary account + an on-demand dedicated (go-librespot + OwnTone) guest engine
  per 2nd account. The churn fixes it needs (graceful SIGTERM, host-name pin, dbus object-cap) are
  already shipped. It is gated on ONE bench test (does AirPlay-2 PTP sync hold across two simultaneous
  OwnTone senders — needs a shared `airptpd`, not yet in the image). Full writeup + the decisive
  experiment: `docs/MULTI-ACCOUNT.md` § "THE one viable path".

## Speakers 0.25.1 — 2026-06-28  (Cleanup: remove leftover probe scaffolding / log spam)
- Removed `CLUSTER-PROBE` (it logged on **every** cluster update = production log spam) and reverted the
  cluster handler to upstream.
- Trimmed `ALIAS-PROBE` to a single concise `device-alias selected: id=N name="…"` line (dropped the
  noisy "NO target_alias_id" branch + the verbose variant).
- Removed the now-unused diagnostic plumbing: `dealer.Request.Raw` (+ its assignment) and the
  command-options-level `target_alias_id` (selection comes at the payload top level). Patch 351 → 290 lines.
- Fork builds (Docker, Go 1.25).

## Speakers 0.25.0 — 2026-06-28  (Cleanup: device-aliases is the only mode; experiments removed)
- **Device-aliases multi-room is now the default and only mode** — no flag to flip. Add HomePods in the
  panel and each appears as its own selectable room in the Spotify Connect menu on one account.
- **Removed the dead experiments:** `persistent_connect` (the failed "3 persistent Connect devices on
  one account" attempt) and the `experiment_aliases` flag — gone from config + code. Also removed the
  per-room multi-engine startup path and the now-unused `persistentConnect()` / `experimentAliases()`
  readers. `connect_aliases` stays as an advanced override (auto-derives from rooms by default).
- Single-engine is unconditional: only the primary room's engine runs; the rest are aliases on it.
- **Known follow-up:** self-healing-on-rename (`selectHomePod`/`healBinding`) is unwired in alias mode
  (it would fight the alias router); `routeAliasOutput`'s id-match covers most renames. To be re-wired
  as a heal-only path.
- All docs re-synced to "multi-room is automatic, no setting." Manager `go vet`/`go test` green (+ darwin cross-build).

## Speakers 0.24.11 — 2026-06-28  (Instant room switching — push alias pick over /events)
- The fork now **emits a `selected_alias` event on its /events ws** the instant a room is picked, and
  the manager handles it in `applyGLEvent` → routes immediately instead of waiting on the (1s) /status
  backstop. Room switch is now ~AirPlay-floor only (~1-2s output switch), no manager-side wait.
- **Fully additive / safe:** unknown event types are ignored by anything that doesn't know them, and the
  /status reseed still re-asserts `selected_alias_id` as a safety net if a push is ever missed.
- **Next-track (song change):** NOT gated by this path — a skip keeps the same AirPlay session (same
  HomePod), so there's no output-switch; the only cost is OwnTone's pipe re-buffer, tunable via
  `buffer_ms`. Left untouched to protect the clean audio; test it and lower `buffer_ms` if it feels slow.
- Fork builds (Docker, Go 1.25); manager `go vet`/`go test` green.

## Speakers 0.24.10 — 2026-06-28  (Faster room switching — 1s alias backstop)
- Room switching works across all rooms! It felt slow because the picked alias only reached the
  manager via the **3 s `/status` backstop** (ws events don't carry `selected_alias_id`). Lowered
  `glReseedInterval` 3 s → **1 s**, so a room pick is noticed + routed within ~1 s (plus AirPlay's
  inherent ~1-2 s output-switch, which can't be removed). Cheap local poll; single engine.

## Speakers 0.24.9 — 2026-06-28  (Fix: duplicate Connect entries — graceful go-librespot restart)
- **Duplicates root:** every go-librespot restart (watchdog, name-forward, rename, add, bitrate) killed
  it with SIGKILL → it couldn't withdraw its zeroconf registration → the old alias entries lingered in
  clients' mDNS caches (~TTL) → the Spotify app showed duplicate devices, piling up per restart (the
  rogue 2nd engine in ≤0.24.7 made it much worse).
- **Fix:** `restartGL` now uses `gracefulKillGroup` — SIGTERM first (go-librespot withdraws its mDNS
  registration cleanly = goodbye packet), hard SIGKILL only as a 3 s fallback on the *old* group (the
  respawn has a new group, never touched). Existing stale entries self-expire in ~2 min.
- Next-track speed: the bulk is AirPlay 2's inherent ~2 s sync buffer to the HomePod (same on any
  AirPlay path, not removable). The one knob is the `buffer_ms` option — now that single-engine is
  stable you can try lowering it (e.g. 350) for a snappier start; default left at 500 to protect
  against dropouts.
- Manager `go vet`/`go test` green (+ darwin cross-build).

## Speakers 0.24.8 — 2026-06-28  (Fix: adding a speaker in alias mode + alias-route flood)
- **Køkken routing confirmed working!** But two follow-on bugs:
- **Adding a speaker started a second engine** (`rooms/r6/go-librespot`) even in alias mode — the add
  handler always called `ensureRunning`. That rogue engine = contention that destabilised the primary's
  OwnTone so it intermittently lost HomePods. Now, in alias mode, adding a room **re-renders + restarts
  the primary engine** to advertise the new alias (no second engine). (Existing rogue engines stop on
  the next add-on restart — the startup loop already skips non-primary in alias mode.)
- **alias-route flooded** (`HomePod … not found` ~10×/sec): on a failed route the bridge never advanced
  `lastAlias`, so it retried every tick. Now it advances on attempt and **retries on a 3 s throttle**.
  The failure log also lists the OwnTone outputs it DID see, to pinpoint any miss.
- Manager `go vet`/`go test` green.

## Speakers 0.24.7 — 2026-06-26  (Harden: reclaim→route + avahi dbus object-leak noise)
- **Reclaim-vs-route:** after a 3-min grace-release + resume, the bridge re-selected the PRIMARY room's
  HomePod (Freja) — now, in alias mode, it immediately re-routes to the *selected* alias's HomePod so
  resume lands on the chosen room, not Freja.
- **avahi "Too many objects for client" flood:** raised `objects-per-client-max=65536` in
  avahi-daemon.conf. OwnTone's AirPlay browsing creates many avahi objects (resolvers/browsers per
  discovered device) and hit the default cap → failed dbus requests + log spam. Lifting the ceiling
  removes the failures (safe — only raises a limit).
- Manager `go vet`/`go test` green.

## Speakers 0.24.6 — 2026-06-26  (BREAKTHROUGH: alias selection decoded → room routing works)
- The raw dump proved Spotify DOES send the pick — `"target_alias_id": 2` sits at the **payload TOP
  level** (sibling of `message_id`/`command`), not inside `command`/`command.options` where we looked.
  And the device advertises both aliases (`aliases=[1="Freja…",2="Køkkenalrum…"]`). So it was never
  gated — just the wrong field path.
- **Fix:** `RequestPayload.TargetAliasId` (top level) is now read → sets `device.SelectedAliasId` →
  exposed on `/status` → the manager's `routeAliasOutput` moves the single OwnTone output to the chosen
  room's HomePod. Picking a room in Spotify's Connect menu now routes the audio there.
- Removed the raw-dump diagnostic (job done). Fork builds (Docker, Go 1.25).
- Known follow-ups: the dbus/avahi object-leak noise (separate from this), and reclaim-vs-route
  interaction after a 3-min grace release (re-route on next tick) — to harden once routing is confirmed.

## Speakers 0.24.5 — 2026-06-26  (Alias selection: raw-capture diagnostic)
- The alias index isn't in any field we modelled (`target_alias_id` is always absent; the cluster never
  reports `DEVICE_ALIAS_CHANGED`). So this build **logs the FULL raw transfer command** (`ALIAS-RAW
  transfer: {...}`) and the device's **advertised alias map** (`aliases=[1=…,2=…]` in CLUSTER-PROBE) —
  to find where (or whether) Spotify sends the pick for a non-certified client, and confirm Køkken is
  even advertised. One clean "tap Køkken" capture on a stable build now reveals it.
- Carries 0.24.2's avahi host-name fix + 0.24.3's slim image + 0.24.4's sane-volume — so it's the build
  to get onto (kills the dbus/avahi churn that's destabilising everything on 0.24.1).

## Speakers 0.24.4 — 2026-06-26  (Fix: Spotify slider starts at 100% — fork advertises initial_volume)
- **Root cause (found in code):** go-librespot's `initState` hardcodes `device.Volume =
  MaxStateVolume` (100%), and under `external_volume:true` nothing ever lowers the *advertised* value —
  so a fresh session reported 100% and the Spotify slider showed 100% (the actual HomePod output was
  still capped to 35% — only the slider "lied").
- **Fix (fork):** `initState` now advertises `initial_volume` (35%) instead of MAX. The Spotify slider
  starts at ~35% on a fresh session — no 100%.
- **Why this beats the external_volume:false route we discussed:** it keeps the current architecture, so
  the physical HomePod button stays fully usable (its scale still matches what you hear) AND the slider
  is sane. external_volume:false would have made the physical button confusing (HomePod scale decoupled
  from perceived loudness) — so this fork tweak gives both, no tradeoff. The bidirectional bridge +
  never-loud cap remain as the backstop.

## Speakers 0.24.3 — 2026-06-26  (Fix: image too big to install — multi-stage slim build)
- **Bug:** 0.24.x built the device-aliases fork *in the final image stage*, baking the Go toolchain +
  module/build cache (hundreds of MB) into the published image → on-device update failed ("An unknown
  error occurred… check Supervisor logs", i.e. pull/extract/disk).
- **Fix:** compile the fork in a throwaway `gl-fork` builder stage (golang:1.25) and `COPY` only the
  15 MB stripped binary into the final image; the runtime libs it links (flac/vorbis/ogg/asound) are in
  the apt block. Verified: the binary runs on a clean bookworm base with just those libs.
- Dropped the obsolete `GL_ALIASES`/`gl_prebuilt` build plumbing (the fork is always built now; it's
  behaviourally identical to stock until `experiment_aliases` is on).

## Speakers 0.24.2 — 2026-06-26  (Stability: avahi host-name collision + panel alias state)
- **Fix: avahi host-name collision loop.** The container's auto hostname collided on the LAN and avahi
  looped renaming (`…-16, -17, -18` every ~20 s, withdrawing/re-registering the host address record =
  constant churn, likely the source of the flakiness). init-podconnect now pins a stable distinct
  `host-name=podconnect`, off the HA host's identity. Worst case = same as before.
- **Fix: panel shows alias rooms as `alias`, not a dead `starting…`.** In alias mode the non-primary
  rooms have no engine of their own (they're aliases on the primary); the panel no longer probes them
  or shows them as a perpetually-starting engine. New `alias` field on `/api/rooms`.
- Volume slider: confirmed the actual HomePod output is capped (never-loud works); the Spotify slider
  showing 100% is a cosmetic artifact of `external_volume` (loudness lives in OwnTone, decoupled from
  the app slider). Left as-is — forcing the slider would mean abandoning external_volume and risking the
  double-attenuation/blast we fixed.
- Manager `go vet`/`go test` green.

## Speakers 0.24.1 — 2026-06-26  (Alias selection decode — CLUSTER-PROBE diagnostic)
- **First-run result:** aliases DO render in Spotify on a non-certified client (multiple rooms show) —
  the display half works. But picking a room arrives as a `transfer` with **no `target_alias_id`**, and
  the cluster reports the active device as one go-librespot doesn't recognise (`transferred to
  <unknown>`) → it stops instead of routing. So the alias id is NOT on the transfer command.
- **Added `CLUSTER-PROBE` logging** in the connect-state cluster handler: dumps `reason`, our device id,
  the cluster's `activeDeviceId`, `devicesThatChanged`, and every cluster device's `name` +
  `selectedAliasId`. One alias-pick now reveals exactly how Spotify encodes the chosen room → lets us
  map it and route (next iteration).
- Patch now 298 lines; compiles + runs (Docker, Go 1.25). Volume confirmed working (starts at the
  never-loud cap by design). Known separate instability: OwnTone mDNS host-name collision loop +
  panel showing alias rooms as "starting…" (single-engine) — to address next.

## Speakers 0.24.0 — 2026-06-24  (Device-aliases as a real one-switch feature — fork ships by default)
- **The fork now ships in the normal image** (publish builds `GL_ALIASES=1` by default; manual dispatch
  with `gl_prebuilt: true` reverts to the prebuilt binary). No more GitHub-Actions dance to test.
- **One-switch + real audio routing.** Turn on `experiment_aliases` (+ restart). Then:
  - aliases auto-derive from your rooms (`connect_aliases` is now only an advanced override);
  - **single-engine mode** — only the primary engine runs; the other rooms become aliases on it (one
    session = no contention); the per-room HomePod pin is suppressed so it can't fight routing;
  - the fork exposes `selected_alias_id` on `/status`; the primary bridge **routes the OwnTone output to
    the chosen room's HomePod** (`routeAliasOutput`) when you pick a room in Spotify's Connect menu.
- Rollback is the switch: `experiment_aliases: false` + restart → today's per-room behaviour, identical.
- Patch extended (9 files, +93/-23) — `/status` selected-alias exposure; applies clean to fresh v0.7.3,
  compiles + runs (Docker, Go 1.25). Manager `go vet`/`go test` green.
- **Unverifiable until you look:** whether Spotify renders aliases for a non-certified client, and the
  exact live selection-signal shape, can only be seen on first run — see `docs/ALIASES-PROBE.md`.

## Speakers 0.23.0 — 2026-06-24  (Stage A: device-aliases probe — multiple Connect devices on one account)
- **The breakthrough path, scaffolded + verified.** Spotify's official `device_aliases` (multiroom
  zones) is the only way to show MULTIPLE selectable PodConnect rooms in the Spotify Connect menu on
  ONE account without contention: ONE go-librespot session advertises N aliases. See
  `docs/ALIASES-PROBE.md` and the saved memory.
- **`podconnect/patches/aliases-v0.7.3.patch`** — verified fork of go-librespot v0.7.3 (8 touchpoints):
  emit `aliases` in zeroconf getInfo + empty `remoteName`; populate `DeviceInfo.device_aliases` +
  `selected_alias_id`; read `target_alias_id` on transfer; log + echo the selection. Applies clean to a
  fresh v0.7.3 checkout and **compiles + runs** (proven in Docker, Go 1.25).
- **Dockerfile `GL_ALIASES` build-arg** (default `0` = prebuilt binary, unchanged). `1` builds the fork.
- **Runtime options `experiment_aliases` (false) + `connect_aliases` ([])** — when on, the primary
  engine advertises the listed rooms as aliases. **Dormant by default; behaviourally identical to stock
  when off.**
- **CI `verify-aliases-patch`** — compile-guards the patch on every change (the release image ships
  prebuilt, so this is the patch's continuous safety net).
- Manager `go vet`/`go test` green; nothing in the existing audio/volume/transport paths changed.

## Speakers 0.22.6 — 2026-06-24  (Tunable skip buffer — `buffer_ms` option)
- **New option `buffer_ms` (default 500)** drives OwnTone's `start_buffer_ms`. LOWER = snappier track
  skips but more "Source is not providing sufficient data" underruns (dropouts) on weak networks;
  HIGHER (700-1000) = rock-solid. Clamped to [50, 2000]; takes effect on add-on restart.
- **Honest note (researched):** the bulk of the ~2 s HomePod next-track latency is **AirPlay 2's
  inherent sync buffer** to the HomePod — the same floor you get AirPlaying Spotify from an iPhone —
  and is **not** removable in config. The pipe backend (go-librespot → FIFO → OwnTone) has no gapless
  option either. `buffer_ms` only tunes the small re-buffer-on-skip slice, not the AirPlay floor.
  If the log shows underruns at 500, raise toward 800.

## Speakers 0.22.5 — 2026-06-24  (Fix: second 100%-blast path — reclaim after release adopted a drifted-loud output)
- **Bug (edge case found in a full state-space sweep):** after the HomePod was freed (grace-release or
  `/api/release`), another AirPlay sender could leave it loud. On Spotify resume, `reclaimHomePod`
  re-selected the output but never re-set its volume; because grace-resume deliberately keeps `capped`
  (to preserve your level), the bidirectional reconcile read the drifted-loud output as a "HomePod
  button move" — **blasting the HomePod AND pushing 100% back to Spotify.**
- **Fix:** on reclaim, re-seat the output volume + canonical at `lastPlayVol` (your last *playing* level,
  or the 35% ceiling if unknown) so the reconcile starts from a known-safe value instead of adopting
  whatever another app left behind.
- Full matrix now covered: fresh claim, transfer (Active+paused), transfer (inactive), own pause/resume,
  track-change gap, go-librespot respawn, and release→reclaim. No remaining auto-blast path.

## Speakers 0.22.4 — 2026-06-24  (Fix: 100% blast when switching output away and back)
- **Bug:** switching Spotify output to another device (e.g. "this Mac") and back blasted the HomePod
  to ~100%. When playback transfers away, go-librespot stays *Active but not-playing* and reports a
  remembered/default volume (100%); the bidirectional reconcile faithfully mirrored that to the
  HomePod. The one-shot `capped` guard only re-armed on an `inactive→active` edge — a transfer never
  makes that edge, so it slipped through (log: `13:44:09 volume -> HomePod 100%`).
- **Fix:** track `lastPlayVol` (last volume seen while *actually playing*) and **re-arm the never-loud
  cap when a foreign, above-ceiling volume appears while not playing** (`gl.VolPct > lastPlayVol &&
  gl.VolPct > 35`). A normal pause/resume keeps the same volume (`==lastPlayVol`) so it is never
  re-capped — your own level is preserved; only a transfer's remembered-loud value trips it.
- Net: output local → back to speaker now returns at the capped level, not 100%.

## Speakers 0.22.1 — 2026-06-23  (EXPERIMENT: persistent_connect — 3 Connect devices on one account)
- **New opt-in option `persistent_connect` (default false).** When on, each room's go-librespot runs
  the **documented headless model**: `zeroconf_enabled: false` + `credentials.type: interactive`,
  which **reuses the credentials persisted during the earlier zeroconf claim** (no browser prompt) and
  registers as a stable Connect device — like real hardware (Sonos etc.). This avoids the
  multi-instance **same-account discovery race** that makes 3 Connect devices on one account flip/kick
  each other (librespot #793) and starve the audio.
- **Default unchanged & byte-identical to before.** Flag off = today's behavior exactly. Flag on =
  experiment; **toggle off to revert instantly.** Claim each room once (so credentials cache) BEFORE
  enabling, else interactive mode has nothing to reuse.
- (0.22.0 had the wrong combo — `type: zeroconf` + discovery off — which would wait forever for a
  claim that can't arrive. 0.22.1 uses the documented `type: interactive` instead.)
- Targets the real goal: 3 Connect devices, switch in the Spotify app, normal audio, one account.
  **Experimental & unverified on hardware** — enable on 2 rooms first, check the go-librespot log
  (`authenticated AP` on each = good); the config may still need tuning based on the log.

## Speakers 0.22.3 — 2026-06-23  (Fix: HomePod pick / Test didn't save — 5s rebuild reset the drawer)
- **The "Plays to HomePod" pick wasn't saving.** The panel rebuilt the whole speaker list every 5 s
  (`loadRooms` → `innerHTML=''`), which recreated the **Save HomePod** button as *disabled*
  mid-interaction — so a pick made just before a refresh couldn't be saved, the output never switched,
  and Test/play kept going to the previously-selected HomePod.
- Fix: while the primary's ⚙ Settings drawer is **open**, the 5 s tick no longer rebuilds the card list
  (it just refreshes the picker in place); and the Save button is re-enabled whenever a pick is pending.
- Now: open Settings → pick a HomePod → **Save HomePod** sticks → Test/play go to that HomePod.

## Speakers 0.22.2 — 2026-06-23  (Config-tab cleanup — drop dead legacy options)
- **Removed `speaker_name` + `homepod_name` from the add-on Configuration tab.** They were only ever
  first-boot **migration seeds** (read solely by `migrateLocked`, which runs once when `rooms.json` is
  absent) — dead at runtime. Naming + HomePod selection live in the **panel** (Add speaker / ✎ Rename /
  ⚙ Settings). The tab now shows only real global settings: bitrate, network_interface, grace_minutes,
  attention_token, persistent_connect.
- No runtime change. If HA still shows the old values after updating, just blank them and save.

## Speakers 0.21.2 — 2026-06-22  (Two small UX/doc clarifications)
- **Panel hint** now says a speaker appears in Home Assistant only after you've played to it once from
  Spotify (the zeroconf-visibility gotcha), and that **⏹ Stop** is account-agnostic.
- **DOCS:** documented that account-agnostic stop lives in the panel (⏹) + Siri by design, and added a
  copy-paste `rest_command` so HA automations/voice can call `/api/stop` directly if cross-account stop
  is wanted from HA — without re-coupling Control to the add-on.

## Speakers 0.21.1 — 2026-06-22  (Housekeeping — no behavior change)
- Fixed a stale code comment that still described the (removed) 0.20 one-directional mirror; the
  volume path is the bidirectional `decideVolume` reconcile (0.21.0).
- Gave `Dockerfile` `ARG BUILD_FROM` a default so a bare `docker build` / linter no longer warns
  (`InvalidDefaultArgInFrom`); CI still overrides it per-arch.
- Docs: reconciled `FEATURE-STATUS.md` R1/R2 to the 0.21 model, and added a DOCS.md note that a
  Connect device only appears in HA after the account plays to it once (zeroconf visibility).

## Control 0.10.0 — 2026-06-23  (Listening history as REST data tools — `top_tracks` / `recently_played` / `liked`)
- **New response-returning domain services** `podconnect.top_tracks`, `podconnect.recently_played`,
  `podconnect.liked` — each returns `{tracks: [{name, artist, uri}]}` (`SupportsResponse.ONLY`).
- **Why:** browse exposes this data but browse is **WebSocket-only** — out of reach for a REST caller
  like PodVoice's `home_call`. These are **REST** services, so a generic AI assist can *fetch* the
  user's top/recent/liked, reason over it, then play a chosen URI. Built on the auth Control already
  has (no Spotify access shared with PodVoice — it just calls an HA service).
- Complements 0.9.0's `play_from_library` (which plays a collection directly); these *return the list*.
- Account-wide (domain services, not per-entity). Registered once, idempotently. Errors → `{tracks:[]}`.
- NOTE: to consume the response generically, PodVoice's `home_call` needs `return_response` support
  (a small PodVoice-side change) — tracked in that repo.

## Control 0.9.0 — 2026-06-23  (Taste/history as an AI tool — `play_from_library`)
- **New entity service `podconnect.play_from_library`** (additive — doesn't touch existing playback).
  Plays one of the user's own collections on a speaker: **`liked`** (Liked Songs), **`top_tracks`**, or
  **`recent`** (recently played), with optional `shuffle`. This is the direct "play something I like /
  play my recent" tool a voice assistant (HA Assist / PodVoice) can call — beyond explicit search.
- Builds on the scopes/data Control already had (`user-top-read`, `user-read-recently-played`,
  `user-library-read`). Re-uses the existing 403-tolerant send + coordinator refresh.
- Combined surface for an AI to find music: **search** (`media_player.search_media`) + **play by name**
  (`media_player.play_media`, 0.8.0) + **taste/history** (`play_from_library`, this) + **browse**.

## Control 0.8.0 — 2026-06-22  (Play-by-name via the standard media_player.play_media — fixes R5 cleanly)
- **`media_player.play_media` now accepts a free-text name, not just a Spotify URI.** When
  `media_content_id` isn't a `spotify:` URI, Control treats it as a **search query** and plays the
  top-ranked match (same relevance + popularity ranking as search). So "play Dua Lipa" works in **one
  standard call**: `media_player.play_media` on the Control entity, `media_content_id: "Dua Lipa"`,
  `media_content_type: "music"` (also `artist`/`album`/`playlist`/`podcast`/`episode`).
- **This is the right home for R5.** A generic caller (HA Assist, a voice agent like PodVoice, a
  script) plays music with the *standard* HA service — no bespoke API, no caller-side search→play
  stitching, no PodConnect-specific code in the caller. PodVoice 0.11.0 correctly went fully generic;
  this is the PodConnect-side capability that makes its generic `home_call` "just work".
- URIs still play exactly as before (track/episode → uris; album/playlist/artist → context_uri).

## Speakers 0.21.0 — 2026-06-22  (Bring back physical HomePod volume — without the oscillation)
- **Turning the HomePod up/down physically works again.** 0.20.0 went one-directional and lost the
  "magic" hardware-button → Spotify/HA sync. Restored the **bidirectional** `decideVolume` reconcile —
  but **kept the simple, edge-safe one-shot never-loud cap** (the `capped` latch) instead of the
  0.16–0.17 held-window that actually caused R1/R2.
- **Why this is safe:** the oscillation (90→25→12→17) came from the held-window re-seeding `volCanon`
  every tick, **not** from `decideVolume` — which uses a canonical value + tolerance precisely to avoid
  echo/ping-pong. With the held-window gone, the reconcile is stable (this is how ≤0.14 behaved).
- **Never-loud is now edge-safe:** `capped` resets only on a fresh inactive→active session, so it
  survives paused/released ticks (no more blast-on-claim from a missed edge) and a resume of **your
  own** session is never re-capped (keeps your level).
- Net: physical volume both ways ✅, no oscillation ✅, no blast-on-claim ✅. Needs on-device check.

## Speakers 0.20.0 — 2026-06-22  (Volume: back to standard Spotify Connect — drop the bidirectional relay)
- **Spotify now owns volume, like a normal Connect speaker.** The custom bidirectional volume relay
  (`decideVolume` reconcile + the never-loud held-window: `lastGoodVol`/`capTarget`/`freshCapWindow`/
  `capFreshClaim`) is **gone**. The bridge now **mirrors** go-librespot's reported volume onto the
  HomePod (OwnTone AirPlay output) **one-directionally**. This removes the whole oscillation/echo bug
  class (R1/R2) — the volume can't fight itself anymore.
- **One minimal never-loud guard remains:** a brand-**new** session (inactive→active) has its first
  volume capped to 35% until go-librespot reports ≤35%; then the user owns volume. **Resuming your own
  paused session is *not* a new session, so your level is preserved** (no more 35% nerf).
- **Trade-off (accepted):** a HomePod *hardware* volume button no longer moves the Spotify slider back
  (the back-direction was the source of the complexity). Spotify/HA volume → HomePod still works.
- `external_volume:true` kept (avoids double-attenuation: go-librespot doesn't scale PCM; OwnTone/
  AirPlay applies the level). Transport sync, grace-release, and the duck API are unchanged.
- **Needs on-device verification** — this is the audio path and there's no Go build/device here.

## Speakers 0.19.0 — 2026-06-22  (Reject play-by-query — stop the wrong-music blast, R5)
- **`/api/play?query=…` is now rejected (400) instead of silently resuming.** PodVoice/Gemini was
  calling `POST /api/play?query=Dua Lipa`; `/api/play` ignored the query and sent **resume to every
  room**, so a "play X" voice command un-paused whatever was last loaded on **all** speakers (the
  "weird auto-play / random blast"). go-librespot is a Connect *receiver* with no Web API — it can't
  search/start a track. Now a `?query=` returns a clear 400 pointing callers at the right path.
- **The correct path for "play X"** is the Spotify **Web API** via the Control integration
  (`media_player.play_media` on the speaker entity) — not PodConnect. The PodVoice fix routing voice
  "play" there is tracked separately (different add-on/repo). See [`docs/FEATURE-STATUS.md`](docs/FEATURE-STATUS.md) R5.
- `/api/play` with no `query` still resumes (honoring an optional `room`) exactly as before.

## Speakers 0.18.0 — 2026-06-22  (Stop the volume oscillation + Connect-drop on every pick)
- **Volume no longer jumps around (R2).** The 0.17.0 fresh-session cap re-seeded the reconcile
  (`volCanon=-1`) on every 200 ms tick, which ping-ponged with `decideVolume` (the 90→25→12→17
  cascade). Now the fresh-session window **holds a single frozen level** (`capTarget`, captured when
  the window arms) and **skips the volume reconcile entirely** while it's open — then resumes normal
  bidirectional sync when the window ends. No oscillation.
- **Picking a HomePod no longer drops the Connect device on every tap (R3).** 0.15.0 auto-applied the
  picker on every radio change → each one restarted go-librespot (the Connect speaker blips out of the
  Spotify app). Restored an explicit **Save HomePod** button: the radio just selects; nothing restarts
  until you press Save.
- Known/unchanged: the recurring `/events` websocket reconnects predate these versions (Wave 3,
  0.12.0) and are tracked separately; "auto-play on select" is standard Spotify Connect / the PodVoice
  voice add-on, not PodConnect. See [`docs/FEATURE-STATUS.md`](docs/FEATURE-STATUS.md).

## Speakers 0.17.0 — 2026-06-22  (Never-loud done right + in-panel changelog)
- **A freshly-claimed speaker can no longer blast at 100% — for real this time.** 0.16.0 capped only
  at selection time, but the reconcile then mirrored go-librespot's remembered 100% straight back to
  the HomePod (and a session that attached *paused/released* slipped past the inactive→active edge
  entirely, so the cap never fired). Logs showed the HomePod sitting at 100% for ~20s after a claim.
- **The cap is now a held window, not a one-shot.** On every claim/reclaim the fresh-session clamp is
  armed for a few seconds (`freshCapWindow`) and re-applied each tick, because Spotify re-asserts a
  remembered 100% several times during a claim. A hard backup also clamps the value the reconcile
  pushes to the HomePod while the window is open — so no claim is ever loud.
- **Smarter target — your own resume isn't nerfed.** The clamp target is `lastGoodVol` (the room's
  last steady level), not a hard 35%. So resuming **your own** session after a grace-release returns
  to *your* volume; a brand-new session (where `lastGoodVol` defaults to 35%) still starts quiet, and
  a foreign 100% can never escalate the target.
- **In-panel changelog.** The Speakers panel now has a collapsible **What's new** section showing the
  release history (mirrors the PodVoice panel).

## Speakers 0.16.0 — 2026-06-22  (Never-loud: cap the claim moment, not just steady state)
- **A freshly-claimed speaker no longer blasts at 100%.** Selecting a HomePod output sets no volume,
  so the first audio of a claim played at whatever level the HomePod/another account remembered (often
  100%) for the window before the reconcile caught it. With `external_volume:true` the loudness *is*
  the OwnTone AirPlay output level, so that window was audible full blast.
- **Cap now lands at selection time, at the source.** New `capFreshClaim` lowers a just-(re)selected
  output to the never-loud ceiling (35%) **before** audio flows, in every claim path: reclaim from a
  released HomePod, an explicit panel re-pick (`/api/select`), and the heal/initial selection tick.
  Lower-only — a session already under the cap is never raised. The bridge's steady-state cap stays
  as the backstop.

## Speakers 0.15.0 — 2026-06-22  (Panel cleanup — one primary card, no second picker)
- **The top speaker card *is* the primary.** The separate "Primary speaker — pick its HomePod"
  section is gone. The top card now carries a subtle accent tint and a small `main` pill, so the
  primary reads as primary at a glance — no radio list to choose "which one is main".
- **Re-pointing the primary's HomePod moved into its ⚙ Settings drawer.** A "Plays to HomePod"
  picker (the same live OwnTone AirPlay scan) sits alongside grace/bitrate; **picking applies
  immediately** (no separate Save click), and the drawer stays open across the 5 s refresh.
- **⏏ Release for other apps** lives in that same drawer. The old duplicate global **Test / Stop /
  Release** buttons are removed — per-card 🔊 Test / ⏹ Stop already cover it.
- Dropped the redundant `Primary speaker: …` subline, the play-state banner, and now-dead CSS. Pure
  UI/template change — no API, data-model, or behavior change.

## Speakers 0.14.0 — 2026-06-20  (Attention/duck API — Wave 4)
- **New `/api/attention` duck primitive** so an external agent (a voice-assistant gatekeeper) can
  dip a room's music while it talks, then let it back up — without ever fighting the volume relay.
  `POST {room, level, owner?, ttl_ms?}` engages or **heartbeat-extends** a duck; `POST
  /api/attention/release {room}` ends it; `GET` returns per-room state. Absolute, idempotent target
  with an **owner + deadline**.
- **Auto-release watchdog, built into the API.** A duck holds only as long as the agent keeps
  re-POSTing (heartbeat). Stop — crash, Wi-Fi drop, killed session — and it **auto-releases at the
  deadline** (default 2 s), restoring the pre-duck level. The agent never has to clean up; the music
  can't get stuck quiet.
- **The duck wins, locally.** While active, the per-room bridge **holds the HomePod at the target and
  suspends the volume reconcile**, so a HomePod button or the Spotify mirror can't undo it. Transport
  keeps running — the music plays quietly underneath (the "polite waiter"), exactly as the voice
  design intends. On release the pre-duck level is restored and the reconcile re-seeds.
- **Optional `attention_token`** option: when set, `/api/attention` requires an `X-PodConnect-Token`
  header (this is the one endpoint built for *external* control). Empty = open on a trusted LAN.
- **`ttl_ms` clamped to a 15 s ceiling** so a single large-TTL request + crash can't pin the music
  quiet and defeat the auto-release — the model is "hold only as long as you heartbeat".
- **Never-loud survives a duck.** A fresh session that starts *while* a room is ducked (another
  account grabbing the HomePod mid-conversation) is still capped on release — it can't escape to a
  remembered 100%.
- v1 is instant (no fade); `fade_ms` is accepted and reserved. Contract documented in
  [`docs/ATTENTION-API.md`](docs/ATTENTION-API.md) — the only binding between PodConnect and a
  separate voice project.

## Control 0.7.1 — 2026-06-19  (reverts the 0.7.0 local entities)
- **No duplicate entities.** 0.7.0 surfaced a *second* media_player (+ Release button) per HomePod
  alongside the Spotify Connect one — two players per speaker, which is the wrong UX. Reverted: Control
  is **pure Spotify control again, one entity per Connect device**. The local-speaker plumbing
  (options URL, speakers_api/coordinator, button) is removed.
- **Account-agnostic Stop/Release stays where it belongs:** the add-on **panel** buttons (+ Siri).
  And "stop music" / "pause the kitchen" in HA Assist already works on your *own* playback via the
  Spotify entity — no extra entity needed. (Cross-account voice-stop was deprioritized by design.)
- Keeps 0.6.x search (audiobooks + popularity ranking).

## Control 0.7.0 — 2026-06-19  (superseded by 0.7.1 — reverted)
- **Companion folded into Control.** The separate `podconnect_speakers` integration is retired —
  set the **add-on manager URL** in Control's options (Settings → Devices & Services → PodConnect
  Control → Configure; the HA host's LAN IP on `:8099`) and the account-agnostic local controls
  appear: a **local speaker `media_player`** (pause / play / volume) and a **Release HomePod**
  button **per room** (multi-room aware via `/api/rooms`, with a single-room fallback for older
  add-ons). These are distinct devices from the cloud Spotify Connect entities for the same HomePod.
- **Two things to install, not three:** add-on + Control. Control still works **fully without** the
  add-on URL — it stays a pure Spotify controller, no add-on dependency, no errors when the URL is
  unset or unreachable. Adding/clearing the URL reloads the entry to spin local speakers up/down.

## Control 0.6.1 — 2026-06-19
- **Search picks the version people mean.** When several results share the exact title (e.g. the
  many "Den Danske Sommer" songs), ties are now broken by Spotify **popularity** — so the iconic hit
  wins over a niche cover, instead of whichever Spotify returned first. (Gemini just passes the query;
  this is our ranking, not the prompt.)

## Control 0.6.0 — 2026-06-19
- **Audiobooks / podcasts / episodes in search.** Search now includes `audiobook,show,episode`, so
  "play <a children's bedtime story / audiobook / podcast>" resolves to the real audiobook instead of
  a random same-named song. `play_media` routes episodes as track URIs, shows/audiobooks as contexts.
- Pairs with `docs/gemini-system-prompt.md` (Assist confirms *what* it played + says when it can't)
  and the Gemini "Block none" safety fix for the `PROHIBITED_CONTENT` errors.

## Control 0.5.0 — 2026-06-19
- **Profile insights in Browse + Assist.** Browse Spotify by category: Playlists, **Top
  Artists**, **Top Tracks**, **Recently Played**, **Liked Songs** — each item plays directly.
- Adds OAuth scopes `user-top-read`, `user-read-recently-played`, `user-library-read`.
  **Requires a one-time re-authorization** (reauth, or remove + re-add the integration).
- Browse leaves are play targets (no dead-end drill-in).

## Control 0.4.0 — 2026-06-19
- **Spotify search → HA Assist can choose music.** `SEARCH_MEDIA` + `async_search_media`
  backed by `/search`; the built-in media-search intent plays the top hit on the targeted
  Connect device. Results ranked by name match (exact > prefix > substring). No new scope.

## Control 0.3.x — 2026-06-19
- **Shuffle** and **repeat** support, with **optimistic UI** (instant play/pause/shuffle/
  repeat icons; the 10s poll confirms).

## Control 0.2.0 — 2026-06-18
- media_player per Connect device: transport, volume, browse (playlists), play_media,
  select_source (transfer session).

## Control 0.1.x — 2026-06-18
- Initial integration: Application-Credentials OAuth, device discovery, playback state poll.

---

## Speakers 0.13.0 — 2026-06-20  (cleanup + panel redesign)
- **Panel redesign (Ingress).** The "pick a HomePod" sidebar panel is rebuilt for a clean,
  Home-Assistant-native look — all functionality and behavior unchanged. Card-based speaker list
  with subtle borders/elevation and a clearer name → "HomePod: …" hierarchy; **color-coded status
  pills** (playing → green, idle → grey, released → blue, starting… → amber, needs-verification →
  red) that read correctly in light *and* dark; consistent primary / ghost / destructive button
  styling; selectable HomePod picker rows with a "playing here" indicator; a tidier per-room
  ⚙ Settings drawer; and a responsive layout that holds up in a narrow (~360px) Ingress pane. Still
  a single self-contained HTML string — no external fonts/CSS/JS/images, system font stack only.
- **Dead-code removal.** Dropped the unused `roomStore.setHomePod` (the name-only store setter
  superseded by `setHomePodBinding` / `setName` / `setNameManual` — no callers anywhere) and a stale
  refactor-leftover comment. No behavior change; all tests still pass.

## Speakers 0.12.0 — 2026-06-20  (Wave 3: push-state)
- **go-librespot `/events` websocket instead of per-200ms `/status` polling** in the bridge — cuts
  the multi-room polling churn ~15x and reacts to volume/transport/track changes as they happen.
  Implemented as a **minimal stdlib RFC 6455 client** (no new dependency).
- **Safe + additive:** `/status` seeds on every (re)connect; on any ws error it **falls back to
  polling**; and a **/status re-seed every ~3s while connected** bounds staleness if go-librespot's
  event payloads ever differ from what we map. The bridge's reconcilers + the "never start loud"
  volume cap are unchanged — only the per-tick state SOURCE moved to in-memory pushed state.
- Lays the **track-change signal** (metadata.uri) for the future buffer-flush. New unit tests:
  event→state mapping, ws frame parser, RFC accept-key vector.
- ⚠️ **On-device:** verify the real ws connect + event payload shapes on the VM (the poll fallback +
  3s re-seed keep it working regardless, but confirm the fast-path actually fires).

## Speakers 0.11.1 — 2026-06-19  (never-loud safety fix)
- **A fresh session can no longer start at full blast.** The volume cap was a one-time-per-boot flag,
  so a *second* account's new session (e.g. a family member's Spotify, with a remembered 100%) slipped
  through loud — and the cap was reactive (after audio started). Now: (1) while no session is active
  the HomePod output is held at/under the cap (so the FIRST audio of any new session can't exceed it),
  and (2) EVERY inactive→active transition caps both go-librespot and the HomePod. Re-armed per
  session, proactive, per room. `initial_volume`/cap = 35%%.

## Speakers 0.11.0 — 2026-06-19  (UX-1b: per-room settings)
- **Per-room grace + bitrate, editable in the panel** (⚙ Settings per speaker). Stored in rooms.json;
  empty = inherit the global add-on option (which stays the default). Grace takes effect live; a
  bitrate change re-renders + restarts that room's go-librespot.
- New endpoint `POST /api/rooms/<id>/settings`; `/api/rooms` rows expose effective values + override
  flags. **No config.yaml fields removed** — `speaker_name`/`homepod_name`/`bitrate`/
  `network_interface`/`grace_minutes` all kept (bitrate/grace are now the global defaults).

## Speakers 0.10.2 — 2026-06-19  (panel owns naming)
- **Picking a HomePod now names the speaker after it — for every room, including the primary.** The
  legacy `speaker_name` option no longer overrides an explicit pick (it was only the migration seed);
  only a panel **Rename** pins a custom name. Fixes the primary staying "PodConnect Test" after you
  picked "Køkkenalrum HomePod". Re-Save the selection once on 0.10.2 to apply it to an already-picked
  primary.

## Speakers 0.10.1 — 2026-06-19  (multi-room port fix)
- **Fix: each room's OwnTone now binds its own HTTP/DAAP port.** `renderOTConfig` set
  `websocket_port` but not the library `port`, so every OwnTone instance fell back to the default
  3689. Single-room (r0) happened to match; a **second room** would collide on 3689 and its OwnTone
  would be unreachable. Now `port = <OTPort>` is written per room (r0 still 3689; new rooms 38xx).
- No effect on the working single-room setup.

## Speakers 0.10.0 — 2026-06-19  (UX-1: self-healing naming)
- **Rename a HomePod in Apple Home → it syncs everywhere, automatically.** A room is now bound to its
  HomePod by the **stable OwnTone output id** (not the name), and the selection loop **self-heals**:
  on a rename it persists the new name and (unless you pinned the room name) follows it on the Connect
  device + HA entity, re-rendering + bouncing that room's go-librespot. No re-pick needed.
- **Picking captures the id** (`/api/select` + `POST /api/rooms`); migrated r0 self-populates its id on
  the first tick (matches by name once, then by id forever).
- **Per-room rename in the panel** (`POST /api/rooms/<id>/rename`) — a "✎ Rename" pins a custom name
  (`name_manual`) that the auto-sync won't overwrite.
- New unit tests: `matchOutput` (id-first / name-fallback / sole-device), rooms.json round-trip with
  the new fields.
- **UX-1b (still to do):** per-room grace/bitrate in the panel; shrink the add-on Configuration tab.

## Speakers 0.9.0 — 2026-06-19  (multi-room — needs on-device validation)
- **Multi-room.** N HomePods, each its own (go-librespot + OwnTone) pair, added live from the panel
  ("Add speaker → pick HomePod") with no add-on restart. Per-room volume/transport/grace all
  generalize (one goroutine each).
- **Architecture change:** the Go manager now **forks & supervises** each room's two child processes
  (os/exec; restart-on-exit + the folded go-librespot hang-watchdog + per-room HomePod selection).
  The s6 services `go-librespot`, `owntone`, `gl-watchdog`, `select-homepod` are **removed** — the
  manager owns them. Children run in their own process group (die-with-parent via Pdeathsig).
- **Back-compat:** on first boot the existing single speaker is migrated to room `r0`, keeping its
  **legacy paths + ports** (`/data/go-librespot` creds + device_id, `/data/owntone` library,
  `/srv/media/spotify`, go-librespot 3678 / OwnTone 3689/3688 — HA's watchdog stays on 3689). New
  rooms (idx ≥ 1) get `/data/rooms/<id>` + ports 37xx/38xx/39xx. Room ids/idx are monotonic.
- New API: `GET /api/rooms`, `POST /api/rooms`, `DELETE /api/rooms/<id>`, `GET /api/discover`;
  `/api/state` stays as the room-0 back-compat view. New unit tests: port allocator, rooms.json
  round-trip, add-room uniqueness, device-id stability.
- ⚠️ **Test on the VM first.** This rips out the s6 audio services in favour of manager supervision;
  the Go compiles + unit-tests green, but process-spawning / mDNS / two-rooms-at-once are only
  verifiable on real hardware. See `docs/GREEN-TESTING.md`.

## Speakers 0.8.0 — 2026-06-19
- **Snappy skips:** OwnTone `start_buffer_ms = 500` (was the default 2250 ms output pre-buffer —
  the cause of the ~2–4 s AirPlay skip lag). Maintainer-blessed floor; raise toward 700–1000 ms if
  underruns appear on a weak network.
- **Manager API for the new companion integration:** `POST /api/play` (resume), `PUT /api/volume`
  `{"volume":0..100}`, and a `volume` field added to `GET /api/state`.

## New: PodConnect Speakers integration 0.1.0 — 2026-06-19
- A second, local custom integration (`custom_components/podconnect_speakers/`) that wraps the
  add-on's HTTP API as a real **`media_player`** (+ a "Release HomePod" button), so the
  **account-agnostic Stop/Pause works via HA Assist voice** ("stop the kitchen") and dashboards, in
  the right Area — independent of which Spotify account is playing. `media_pause`/`media_stop` →
  `/api/stop`, `media_play` → `/api/play`, volume → `/api/volume`.
- Distribution note: HACS allows one integration per repo (that's the Spotify `podconnect`
  Control), so install this one **manually** for now (copy the folder to `config/custom_components/`)
  — a dedicated repo / HACS path is a follow-up. Needs Speakers add-on ≥ 0.8.0 for play/volume.

## Speakers 0.7.0 — 2026-06-19
- **Stop button (account-agnostic).** Panel "⏹ Stop music" + `/api/stop` pause go-librespot
  *locally*, so they stop whoever is playing — including a family member's Spotify the Web API
  can't reach — without giving the HomePod away (distinct from Release).
- **HomePod-name forwarding.** Leave `speaker_name` empty → the Connect speaker + HA entity
  auto-name after the HomePod you pick (e.g. "Køkkenalrum"); applied live (go-librespot bounce).
  Device id is now persisted independently of the name, so renaming never spawns a ghost device.
- **Configurable grace-release** via `grace_minutes` (default 3; 0 = free as soon as idle).
- **Picker now-playing line:** shows ▶ playing (with track) / ⏏ released / ⏸ idle.
- CI: `manager/**` now triggers the image build (the manager compiles into the image).

## Speakers 0.6.0 — 2026-06-19
- **Grace-release ("deling").** Hold the HomePod through brief Siri/notification
  interruptions; free it after 3 min idle for other AirPlay apps; reclaim on resume.
  Manual **"⏏ Release HomePod"** button (local pause + free — works regardless of which
  account is playing).

## Speakers 0.5.x — 2026-06-19
- **Bidirectional volume sync** (Spotify/HA ⇄ HomePod buttons, per-output).
- **Transport sync** (play/pause), flicker-free and rapid-tap-safe via confirm-tracking.

## Speakers 0.4.0 — 2026-06-19
- `external_volume: true` + per-output volume + **initial volume cap** (never full blast).

## Speakers 0.2.x–0.3.x — 2026-06-19
- HomePod picker (no typing); **`AirPlay 2` type fix** (HomePods report type "AirPlay 2");
  night-friendly test tone that names its target HomePod.

## Speakers 0.1.x — 2026-06-18
- Initial add-on: go-librespot + per-room OwnTone, Ingress panel, stable device id.
