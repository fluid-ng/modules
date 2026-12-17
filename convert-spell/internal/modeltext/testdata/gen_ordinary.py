#!/usr/bin/env python3
# Writes the ordinary mails of testdata/ordinary, as mailers of every day write them: two
# newsletters, a long one and a longer one, a shipping notice, a reply quoting another, an invoice.
#   python3 -I testdata/gen_ordinary.py testdata/ordinary
# All is written here, nothing taken from a mail: the names are made up, the domains reserved
# (example.org, example.net).
import sys, os
out = sys.argv[1]
os.makedirs(out, exist_ok=True)

FONT = "font-family:Arial,Helvetica,sans-serif;"
P = "margin:0 0 16px 0;" + FONT + "font-size:16px;line-height:24px;color:#444444;"
H2 = "margin:16px 0 8px 0;font-family:Georgia,'Times New Roman',serif;font-size:22px;line-height:28px;color:#1a1a1a;font-weight:bold;"
BTN_TD = "border-radius:4px;mso-padding-alt:12px 24px;"
BTN_A = "display:inline-block;padding:12px 24px;" + FONT + "font-size:16px;line-height:20px;color:#ffffff;text-decoration:none;border-radius:4px;font-weight:bold;"

SUJETS = [
    ("Le potager d'hiver", "Les poireaux, les choux et la mâche tiennent le froid sans peine. Un voile posé le soir suffit les nuits de gel, et l'arrosage se fait le matin, jamais en fin de journée."),
    ("Atelier de reliure", "Nous ouvrons trois séances le samedi matin pour apprendre la reliure à la japonaise. Le papier, l'aiguille et le fil sont fournis ; venez avec un carnet à refaire si vous en avez un."),
    ("La bibliothèque déménage", "Pendant les travaux, les prêts continuent dans la salle des fêtes. Les horaires restent les mêmes, et la boîte de retour reste devant l'ancienne entrée jusqu'à la fin du mois."),
    ("Recette : soupe de potiron", "Faites revenir un oignon, ajoutez le potiron en dés, couvrez d'eau et laissez cuire vingt minutes. Mixez avec une cuillère de crème et une pincée de muscade."),
    ("Les horaires de décembre", "Le magasin ouvre le dimanche matin pendant tout le mois de décembre. Les retraits de commande se font à l'accueil, sur présentation du numéro reçu par courriel."),
    ("Balade du dimanche", "Départ à neuf heures devant la mairie pour une boucle de douze kilomètres par le bois et les étangs. Prévoyez de bonnes chaussures et de quoi pique-niquer."),
    ("Le concours photo", "Le thème de cette année est la lumière du matin. Chaque participant envoie trois photos au plus ; le jury se réunit en janvier et les lauréats seront exposés au printemps."),
    ("Nouveaux livres au rayon jeunesse", "Une vingtaine d'albums sont arrivés, dont plusieurs sur les saisons et les animaux de la forêt. Ils sont à emprunter dès cette semaine, trois par carte."),
    ("Réparer plutôt que jeter", "Le café de la réparation revient le premier samedi du mois. Grille-pain, lampes, vélos et vêtements : des bénévoles vous aident à remettre en état ce qui peut l'être."),
    ("Le marché de Noël", "Une quarantaine d'exposants seront présents sur la place, avec des produits locaux, de l'artisanat et un stand de crêpes tenu par l'association des parents d'élèves."),
]

def article(i, titre, texte, lien):
    return f'''<tr>
<td class="pad" style="padding:24px 32px 0 32px;">
<!--[if mso]><table role="presentation" width="536" cellpadding="0" cellspacing="0" border="0"><tr><td><![endif]-->
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="max-width:536px;">
<tr><td class="dark-card" style="padding:0;background-color:#ffffff;">
<img src="https://img.example.org/lettre/{i}.jpg" width="536" alt="{titre}" style="display:block;width:100%;max-width:536px;height:auto;border:0;outline:none;text-decoration:none;">
<h2 class="dark-text" style="{H2}">{titre}</h2>
<p class="dark-text" style="{P}">{texte}</p>
<p class="dark-text" style="{P}">{texte.split('.')[0]}. Toutes les informations sont sur notre site, rubrique « Agenda ».</p>
<table role="presentation" cellpadding="0" cellspacing="0" border="0" style="margin:0 0 8px 0;">
<tr><td align="center" bgcolor="#0b5cad" style="{BTN_TD}"><a href="{lien}" target="_blank" style="{BTN_A}">Lire la suite</a></td></tr>
</table>
</td></tr>
</table>
<!--[if mso]></td></tr></table><![endif]-->
</td>
</tr>
<tr><td style="padding:24px 32px 0 32px;"><div style="border-top:1px solid #e5e5e5;height:1px;line-height:1px;font-size:1px;">&nbsp;</div></td></tr>
'''

def colonnes(i, a, b):
    def col(t, x):
        return f'''<td class="col" width="268" valign="top" style="width:268px;padding:0 0 16px 0;">
<img src="https://img.example.org/lettre/c{i}.jpg" width="252" alt="" style="display:block;width:252px;height:auto;border:0;">
<p class="dark-text" style="margin:12px 0 4px 0;{FONT}font-size:18px;line-height:24px;color:#1a1a1a;font-weight:bold;">{t}</p>
<p class="dark-text" style="margin:0;{FONT}font-size:14px;line-height:20px;color:#555555;">{x}</p>
</td>'''
    return f'''<tr><td style="padding:24px 32px 0 32px;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0"><tr>
{col(*a)}
<td class="gutter" width="16" style="width:16px;font-size:0;line-height:0;">&nbsp;</td>
{col(*b)}
</tr></table>
</td></tr>
'''

STYLE_LETTRE = '''
body,table,td,a{-webkit-text-size-adjust:100%;-ms-text-size-adjust:100%}
table,td{mso-table-lspace:0pt;mso-table-rspace:0pt}
img{-ms-interpolation-mode:bicubic;border:0;height:auto;line-height:100%;outline:none;text-decoration:none}
table{border-collapse:collapse!important}
body{height:100%!important;margin:0!important;padding:0!important;width:100%!important}
a[x-apple-data-detectors]{color:inherit!important;text-decoration:none!important;font-size:inherit!important;font-family:inherit!important;font-weight:inherit!important;line-height:inherit!important}
u + #body a{color:inherit;text-decoration:none;font-size:inherit;font-family:inherit;font-weight:inherit;line-height:inherit}
#MessageViewBody a{color:inherit;text-decoration:none;font-size:inherit;font-family:inherit;font-weight:inherit;line-height:inherit}
.ExternalClass{width:100%}
.ExternalClass,.ExternalClass p,.ExternalClass span,.ExternalClass font,.ExternalClass td,.ExternalClass div{line-height:100%}
@media only screen and (max-width:620px){
.container{width:100%!important;max-width:100%!important}
.col{display:block!important;width:100%!important}
.gutter{display:none!important}
.pad{padding-left:16px!important;padding-right:16px!important}
h2{font-size:20px!important;line-height:26px!important}
}
@media (prefers-color-scheme:dark){
.dark-bg{background-color:#1e1e1e!important}
.dark-card{background-color:#2a2a2a!important}
.dark-text{color:#eeeeee!important}
}
[data-ogsc] .dark-text{color:#eeeeee!important}
[data-ogsb] .dark-bg{background-color:#1e1e1e!important}
'''

def lettre(nom, n_articles, n_colonnes, titre):
    corps = []
    for i in range(n_articles):
        t, x = SUJETS[i % len(SUJETS)]
        if i >= len(SUJETS):
            t = f"{t} ({i // len(SUJETS) + 1})"
        corps.append(article(i, t, x, f"https://www.example.org/agenda/{i}"))
        if n_colonnes and i % (n_articles // n_colonnes) == 1:
            a = SUJETS[(i + 3) % len(SUJETS)]
            b = SUJETS[(i + 5) % len(SUJETS)]
            corps.append(colonnes(i, (a[0], a[1][:120] + "…"), (b[0], b[1][:120] + "…")))
    html = f'''<!DOCTYPE html>
<html lang="fr" xmlns="http://www.w3.org/1999/xhtml" xmlns:v="urn:schemas-microsoft-com:vml" xmlns:o="urn:schemas-microsoft-com:office:office">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="x-apple-disable-message-reformatting">
<meta name="color-scheme" content="light dark">
<meta name="supported-color-schemes" content="light dark">
<title>{titre}</title>
<!--[if mso]><noscript><xml><o:OfficeDocumentSettings><o:PixelsPerInch>96</o:PixelsPerInch></o:OfficeDocumentSettings></xml></noscript><![endif]-->
<style>{STYLE_LETTRE}</style>
</head>
<body id="body" class="dark-bg" style="margin:0;padding:0;background-color:#f2f2f2;">
<div style="display:none;max-height:0;overflow:hidden;mso-hide:all;font-size:1px;line-height:1px;color:#f2f2f2;opacity:0;">Au programme ce mois-ci : le potager d'hiver, un atelier de reliure et le marché de Noël.&#8199;&#65279;&#847;&#8199;&#65279;&#847;</div>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="#f2f2f2" class="dark-bg">
<tr><td align="center" style="padding:16px 8px;">
<table role="presentation" class="container dark-card" width="600" cellpadding="0" cellspacing="0" border="0" bgcolor="#ffffff" style="width:600px;max-width:600px;background-color:#ffffff;">
<tr><td style="padding:12px 32px;{FONT}font-size:12px;line-height:16px;color:#777777;text-align:right;" class="dark-text">
<a href="https://www.example.org/lettre/en-ligne" style="color:#777777;text-decoration:underline;">Voir ce message dans le navigateur</a>
</td></tr>
<tr><td style="padding:8px 32px 0 32px;" class="pad">
<a href="https://www.example.org/"><img src="https://img.example.org/logo.png" width="180" height="48" alt="Les Amis d'Exemple-sur-Loire" style="display:block;border:0;"></a>
</td></tr>
<tr><td style="padding:16px 32px 0 32px;" class="pad">
<h1 class="dark-text" style="margin:0;font-family:Georgia,'Times New Roman',serif;font-size:30px;line-height:36px;color:#1a1a1a;">{titre}</h1>
</td></tr>
{''.join(corps)}
<tr><td class="dark-bg" style="padding:24px 32px;background-color:#f7f7f7;{FONT}font-size:12px;line-height:18px;color:#777777;">
<p style="margin:0 0 8px 0;">Les Amis d'Exemple-sur-Loire, 12 rue des Tilleuls, 00000 Exemple-sur-Loire.</p>
<p style="margin:0 0 8px 0;">Vous recevez cette lettre parce que vous êtes adhérent de l'association.</p>
<p style="margin:0;"><a href="https://www.example.org/preferences" style="color:#777777;text-decoration:underline;">Gérer mes préférences</a> · <a href="https://www.example.org/desinscription" style="color:#777777;text-decoration:underline;">Se désinscrire</a></p>
<table role="presentation" cellpadding="0" cellspacing="0" border="0" style="margin-top:12px;"><tr>
<td style="padding-right:8px;"><a href="https://social.example.net/amis"><img src="https://img.example.org/icones/a.png" width="24" height="24" alt="Réseau A" style="display:block;border:0;"></a></td>
<td style="padding-right:8px;"><a href="https://video.example.net/amis"><img src="https://img.example.org/icones/b.png" width="24" height="24" alt="Réseau B" style="display:block;border:0;"></a></td>
</tr></table>
</td></tr>
</table>
</td></tr>
</table>
<img src="https://suivi.example.net/o/AbcDef0a1b2c3d" width="1" height="1" alt="" style="display:block;border:0;width:1px;height:1px;">
</body>
</html>
'''
    open(os.path.join(out, nom), "w").write(html)

lettre("lettre.html", 22, 4, "La lettre de novembre")
lettre("lettre-longue.html", 52, 10, "Le programme de l'hiver")

# A shipping notice.
open(os.path.join(out, "notification.html"), "w").write(f'''<!DOCTYPE html>
<html lang="fr"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Votre commande est expédiée</title>
<style>
body{{margin:0;padding:0;background:#eef1f4}}
.wrap{{width:100%;background:#eef1f4;padding:24px 0}}
.card{{max-width:560px;margin:0 auto;background:#ffffff;border-radius:8px}}
.btn{{display:inline-block;background:#1f7a4d;color:#ffffff!important;text-decoration:none;padding:12px 20px;border-radius:6px;font-weight:bold}}
.small{{font-size:12px;color:#6b7280}}
@media (max-width:600px){{.card{{border-radius:0}}}}
</style></head>
<body>
<div class="wrap">
<table role="presentation" class="card" width="560" cellpadding="0" cellspacing="0" border="0" align="center">
<tr><td style="padding:24px 28px 8px 28px;{FONT}">
<img src="https://img.example.org/boutique/logo.png" width="140" height="36" alt="La Boutique Exemple" style="display:block;border:0;">
</td></tr>
<tr><td style="padding:8px 28px;{FONT}font-size:16px;line-height:24px;color:#111827;">
<p style="margin:0 0 12px 0;font-size:20px;font-weight:bold;">Votre commande est en route</p>
<p style="margin:0 0 12px 0;">Bonjour,</p>
<p style="margin:0 0 12px 0;">Votre commande n° 2026-11420 a été remise au transporteur ce matin. Elle devrait arriver sous deux à trois jours ouvrés.</p>
<p style="margin:0 0 20px 0;">Numéro de suivi : <strong>EX 0000 1142 0FR</strong></p>
<p style="margin:0 0 24px 0;"><a class="btn" href="https://www.example.org/suivi/EX00001142">Suivre mon colis</a></p>
</td></tr>
<tr><td style="padding:0 28px 16px 28px;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border-top:1px solid #e5e7eb;{FONT}font-size:14px;line-height:20px;color:#374151;">
<tr><td style="padding:12px 0;">Théière en fonte, 0,8 l</td><td align="right" style="padding:12px 0;">1 × 34,90 €</td></tr>
<tr><td style="padding:12px 0;border-top:1px solid #f3f4f6;">Thé vert, sachet de 100 g</td><td align="right" style="padding:12px 0;border-top:1px solid #f3f4f6;">2 × 7,50 €</td></tr>
<tr><td style="padding:12px 0;border-top:1px solid #e5e7eb;font-weight:bold;">Total payé</td><td align="right" style="padding:12px 0;border-top:1px solid #e5e7eb;font-weight:bold;">49,90 €</td></tr>
</table>
</td></tr>
<tr><td class="small" style="padding:16px 28px 24px 28px;{FONT}font-size:12px;line-height:18px;color:#6b7280;">
<p style="margin:0 0 6px 0;">Une question sur votre commande ? Répondez simplement à ce message.</p>
<p style="margin:0;">La Boutique Exemple, 3 place du Marché, 00000 Exemple-la-Ville.</p>
</td></tr>
</table>
</div>
</body></html>
''')

# A reply written in Outlook, quoting one written in Gmail.
WORD = '''<!--
/* Font Definitions */
@font-face
	{font-family:"Cambria Math";
	panose-1:2 4 5 3 5 4 6 3 2 4;}
@font-face
	{font-family:Calibri;
	panose-1:2 15 5 2 2 2 4 3 2 4;}
@font-face
	{font-family:Aptos;}
/* Style Definitions */
p.MsoNormal, li.MsoNormal, div.MsoNormal
	{margin:0cm;
	font-size:11.0pt;
	font-family:"Aptos",sans-serif;
	mso-ligatures:standardcontextual;
	mso-fareast-language:EN-US;}
a:link, span.MsoHyperlink
	{mso-style-priority:99;
	color:#467886;
	text-decoration:underline;}
span.EmailStyle18
	{mso-style-type:personal-reply;
	font-family:"Aptos",sans-serif;
	color:windowtext;}
.MsoChpDefault
	{mso-style-type:export-only;
	font-size:10.0pt;
	mso-ligatures:none;}
@page WordSection1
	{size:612.0pt 792.0pt;
	margin:70.85pt 70.85pt 70.85pt 70.85pt;}
div.WordSection1
	{page:WordSection1;}
-->'''
open(os.path.join(out, "reponse.html"), "w").write(f'''<html xmlns:v="urn:schemas-microsoft-com:vml" xmlns:o="urn:schemas-microsoft-com:office:office" xmlns:w="urn:schemas-microsoft-com:office:word" xmlns:m="http://schemas.microsoft.com/office/2004/12/omml" xmlns="http://www.w3.org/TR/REC-html40">
<head>
<meta http-equiv="Content-Type" content="text/html; charset=utf-8">
<meta name="Generator" content="Microsoft Word 15 (filtered medium)">
<style>{WORD}</style><!--[if gte mso 9]><xml>
<o:shapedefaults v:ext="edit" spidmax="1026" />
</xml><![endif]--><!--[if gte mso 9]><xml>
<o:shapelayout v:ext="edit">
<o:idmap v:ext="edit" data="1" />
</o:shapelayout></xml><![endif]-->
</head>
<body lang="FR" link="#467886" vlink="#96607D" style="word-wrap:break-word">
<div class="WordSection1">
<p class="MsoNormal">Bonjour Camille,<o:p></o:p></p>
<p class="MsoNormal"><o:p>&nbsp;</o:p></p>
<p class="MsoNormal">Merci pour le compte rendu. Je suis d'accord avec la date du 4 décembre pour la réunion du bureau ; je réserve la petite salle et je préviens le traiteur pour le café.<o:p></o:p></p>
<p class="MsoNormal"><o:p>&nbsp;</o:p></p>
<p class="MsoNormal">Pour le budget, je reprends les chiffres de l'an dernier et je t'envoie une première version vendredi.<o:p></o:p></p>
<p class="MsoNormal"><o:p>&nbsp;</o:p></p>
<p class="MsoNormal">Bonne journée,<o:p></o:p></p>
<p class="MsoNormal">Dominique<o:p></o:p></p>
<p class="MsoNormal"><span style="font-size:9.0pt;color:#595959">Trésorier — Les Amis d'Exemple-sur-Loire<o:p></o:p></span></p>
<p class="MsoNormal"><o:p>&nbsp;</o:p></p>
<div style="border:none;border-top:solid #E1E1E1 1.0pt;padding:3.0pt 0cm 0cm 0cm">
<p class="MsoNormal"><b><span lang="FR" style="font-size:11.0pt;font-family:&quot;Calibri&quot;,sans-serif">De&nbsp;:</span></b><span lang="FR" style="font-size:11.0pt;font-family:&quot;Calibri&quot;,sans-serif"> Camille &lt;camille@example.org&gt;<br>
<b>Envoyé&nbsp;:</b> mardi 17 novembre 2026 10:12<br>
<b>À&nbsp;:</b> Dominique &lt;dominique@example.org&gt;<br>
<b>Objet&nbsp;:</b> Re: Réunion du bureau<o:p></o:p></span></p>
</div>
<p class="MsoNormal"><o:p>&nbsp;</o:p></p>
<div>
<div>
<p class="MsoNormal">Bonjour Dominique,<o:p></o:p></p>
<p class="MsoNormal">Voici le compte rendu de la dernière réunion. Deux points restent ouverts : la date du prochain bureau et le budget des fêtes de fin d'année.<o:p></o:p></p>
<p class="MsoNormal">Je propose le 4 décembre à 18 heures.<o:p></o:p></p>
<p class="MsoNormal">Camille<o:p></o:p></p>
</div>
<p class="MsoNormal"><o:p>&nbsp;</o:p></p>
<div class="gmail_quote">
<div dir="ltr" class="gmail_attr">Le lun. 16 nov. 2026 à 18:40, Dominique &lt;<a href="mailto:dominique@example.org">dominique@example.org</a>&gt; a écrit&nbsp;:<br></div>
<blockquote class="gmail_quote" style="margin:0px 0px 0px 0.8ex;border-left:1px solid rgb(204,204,204);padding-left:1ex">
<div dir="ltr">Bonsoir Camille,<div><br></div><div>Peux-tu m'envoyer le compte rendu quand il sera prêt ? Je voudrais le relire avant de fixer la date.</div><div><br></div><div>Merci,</div><div>Dominique</div></div>
</blockquote>
</div>
</div>
</div>
</body>
</html>
''')

# An invoice.
lignes = []
articles = ["Cahiers grand format", "Stylos à bille, boîte de 50", "Ramettes de papier A4", "Classeurs à levier", "Agrafeuse de bureau",
            "Enveloppes C5, boîte de 500", "Surligneurs, lot de 6", "Chemises cartonnées", "Ruban adhésif", "Trombones, boîte de 1000"]
for i in range(25):
    nom = articles[i % len(articles)]
    q = 1 + (i * 7) % 9
    pu = 2.5 + (i * 13) % 40
    td = f"padding:8px 10px;border-bottom:1px solid #dddddd;{FONT}font-size:13px;line-height:18px;color:#222222;"
    lignes.append(f'''<tr>
<td style="{td}">REF-{1000 + i}</td>
<td style="{td}">{nom}</td>
<td style="{td}text-align:right;">{q}</td>
<td style="{td}text-align:right;">{pu:.2f} €</td>
<td style="{td}text-align:right;">{q * pu:.2f} €</td>
</tr>''')
th = f"padding:8px 10px;background-color:#f0f0f0;border-bottom:2px solid #bbbbbb;{FONT}font-size:12px;font-weight:bold;color:#333333;text-align:left;"
open(os.path.join(out, "facture.html"), "w").write(f'''<!DOCTYPE html>
<html lang="fr"><head><meta charset="utf-8"><title>Facture F-2026-0457</title></head>
<body style="margin:0;padding:24px;background-color:#ffffff;">
<table role="presentation" width="680" cellpadding="0" cellspacing="0" border="0" style="width:680px;{FONT}">
<tr>
<td valign="top" style="{FONT}font-size:13px;line-height:19px;color:#222222;">
<p style="margin:0;font-size:20px;font-weight:bold;">Fournitures Exemple</p>
<p style="margin:4px 0 0 0;">8 avenue des Peupliers<br>00000 Exemple-les-Bains</p>
</td>
<td valign="top" align="right" style="{FONT}font-size:13px;line-height:19px;color:#222222;">
<p style="margin:0;font-size:18px;font-weight:bold;">Facture F-2026-0457</p>
<p style="margin:4px 0 0 0;">Date : 18 novembre 2026<br>Échéance : 18 décembre 2026</p>
</td>
</tr>
<tr><td colspan="2" style="padding:24px 0 8px 0;{FONT}font-size:13px;line-height:19px;color:#222222;">
<p style="margin:0;"><b>Client :</b> Les Amis d'Exemple-sur-Loire, 12 rue des Tilleuls, 00000 Exemple-sur-Loire</p>
</td></tr>
</table>
<table width="680" cellpadding="0" cellspacing="0" border="0" style="width:680px;border-collapse:collapse;margin-top:8px;">
<tr><th style="{th}">Référence</th><th style="{th}">Désignation</th><th style="{th}text-align:right;">Qté</th><th style="{th}text-align:right;">PU HT</th><th style="{th}text-align:right;">Total HT</th></tr>
{''.join(lignes)}
</table>
<table width="680" cellpadding="0" cellspacing="0" border="0" style="width:680px;margin-top:12px;{FONT}font-size:13px;color:#222222;">
<tr><td align="right" style="padding:4px 10px;">Total HT</td><td align="right" width="120" style="padding:4px 10px;">1 254,50 €</td></tr>
<tr><td align="right" style="padding:4px 10px;">TVA 20 %</td><td align="right" style="padding:4px 10px;">250,90 €</td></tr>
<tr><td align="right" style="padding:8px 10px;font-weight:bold;border-top:2px solid #222222;">Total TTC</td><td align="right" style="padding:8px 10px;font-weight:bold;border-top:2px solid #222222;">1 505,40 €</td></tr>
</table>
<p style="margin:24px 0 0 0;{FONT}font-size:11px;line-height:16px;color:#888888;">Paiement par virement à réception. En cas de retard, une pénalité égale à trois fois le taux d'intérêt légal sera appliquée, ainsi qu'une indemnité forfaitaire de 40 € pour frais de recouvrement.</p>
<p style="margin:8px 0 0 0;{FONT}font-size:11px;line-height:16px;color:#888888;">Fournitures Exemple, SARL au capital de 10 000 €.</p>
</body></html>
''')
