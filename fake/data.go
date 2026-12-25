package fake

// The word lists are short on purpose: enough for values to look varied in a
// test, small enough to read. Changing one changes every value drawn after
// it, so goldens written from faked data change too.

var firstNames = []string{
	"Ada", "Alan", "Amara", "Ana", "Arjun", "Beatriz", "Bilal", "Chen", "Clara", "Dara",
	"David", "Elena", "Emeka", "Farah", "Felix", "Grace", "Hana", "Hugo", "Ida", "Imran",
	"Iris", "Jamal", "Jun", "Kai", "Karin", "Lars", "Leila", "Lin", "Lucia", "Malik",
	"Mara", "Mateo", "Maya", "Mei", "Nadia", "Nia", "Noah", "Omar", "Pablo", "Priya",
	"Rafael", "Rania", "Ravi", "Rosa", "Sami", "Sara", "Sofia", "Tariq", "Tomas", "Uma",
	"Victor", "Wen", "Yara", "Yusuf", "Zara", "Zoe",
}

var lastNames = []string{
	"Abara", "Adams", "Alvarez", "Bauer", "Bose", "Brown", "Castillo", "Chowdhury", "Costa", "Diallo",
	"Dubois", "Eriksen", "Fernandes", "Fischer", "Garcia", "Haddad", "Hopper", "Ibrahim", "Ito", "Jensen",
	"Kapoor", "Khan", "Kim", "Kowalski", "Lambert", "Lee", "Lovelace", "Mendes", "Moreau", "Murphy",
	"Nakamura", "Nguyen", "Novak", "Okafor", "Olsen", "Park", "Patel", "Petrov", "Quinn", "Rahman",
	"Reyes", "Rossi", "Santos", "Schmidt", "Silva", "Singh", "Tanaka", "Turing", "Varga", "Wang",
	"Weber", "Yilmaz", "Zhang",
}

var domains = []string{"example.com", "example.org", "example.net"}

var companySuffixes = []string{"Labs", "Works", "Studio", "Group", "Systems", "Co"}

var words = []string{
	"amber", "anchor", "apple", "arrow", "atlas", "autumn", "badge", "basket", "beacon", "birch",
	"blossom", "bridge", "brook", "cabin", "candle", "canvas", "canyon", "cedar", "chalk", "cherry",
	"cinder", "clover", "comet", "copper", "coral", "cotton", "crane", "crystal", "dawn", "delta",
	"desert", "dune", "echo", "ember", "falcon", "feather", "fern", "field", "flint", "forest",
	"fountain", "garden", "glacier", "harbor", "hazel", "heron", "hollow", "honey", "island", "ivory",
	"jasper", "juniper", "kettle", "lagoon", "lantern", "laurel", "leaf", "lemon", "linen", "maple",
	"marble", "meadow", "mint", "moss", "mountain", "nectar", "north", "oak", "ocean", "olive",
	"orbit", "orchard", "paper", "pebble", "pepper", "pine", "planet", "plum", "prairie", "quartz",
	"quill", "rain", "raven", "reef", "ridge", "river", "rocket", "saffron", "sage", "salt",
	"sand", "shadow", "shell", "silver", "slate", "spark", "spruce", "stone", "storm", "summit",
	"sun", "thistle", "thunder", "timber", "trail", "tulip", "valley", "velvet", "violet", "wave",
	"willow", "window", "winter", "wren", "yarrow", "zephyr",
}
